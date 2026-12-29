package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

const (
	maxSkillHeaderBytes = 4096
	maxMCPConfigBytes   = 256 * 1024
)

// estimateSessionDefinitions measures actual workspace skill catalog frontmatter
// bytes (and configured MCP server count when a local .mcp.json exists) without
// fabricating numbers when no reliable local definitions exist.
func estimateSessionDefinitions(cwd string, provider protocol.Provider) *protocol.DefinitionsEstimate {
	if strings.TrimSpace(cwd) == "" {
		return nil
	}
	base, err := os.OpenRoot(cwd)
	if err != nil {
		return nil
	}
	defer base.Close()

	dirs := []string{".agents/skills"}
	if provider == protocol.ProviderPi {
		dirs = append(dirs, ".pi/skills")
	}
	seenSkills := make(map[string]struct{})
	var skillBytes int64
	skillCount := 0
	for _, dir := range dirs {
		entries, err := fs.ReadDir(base.FS(), dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if !entry.IsDir() || strings.HasPrefix(name, ".") {
				continue
			}
			if _, dup := seenSkills[name]; dup {
				continue
			}
			rel := filepath.Join(dir, name, "SKILL.md")
			info, err := base.Stat(rel)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			f, err := base.Open(rel)
			if err != nil {
				continue
			}
			buf, _ := io.ReadAll(io.LimitReader(f, maxSkillHeaderBytes))
			_ = f.Close()
			seenSkills[name] = struct{}{}
			skillCount++
			skillBytes += int64(len(name)) + measureSkillCatalogBytes(buf)
		}
	}

	mcpCount := countWorkspaceMCPServers(base, provider)
	if skillCount == 0 || skillBytes <= 0 {
		// Without measured definition bytes, omit the estimate honestly instead of
		// inventing arbitrary token counts per MCP server.
		return nil
	}
	estTokens := max(int64(1), (skillBytes+3)/4)
	return &protocol.DefinitionsEstimate{
		EstimatedTokens: estTokens,
		SkillCount:      skillCount,
		MCPServerCount:  mcpCount,
	}
}

func measureSkillCatalogBytes(buf []byte) int64 {
	trimmed := bytes.TrimSpace(buf)
	if len(trimmed) == 0 {
		return 0
	}
	if bytes.HasPrefix(trimmed, []byte("---")) {
		rest := trimmed[3:]
		if nl := bytes.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
			if end := bytes.Index(rest, []byte("\n---")); end >= 0 {
				return int64(len(bytes.TrimSpace(rest[:end])))
			}
		}
	}
	return int64(min(len(trimmed), 512))
}

func countWorkspaceMCPServers(base *os.Root, provider protocol.Provider) int {
	paths := []string{".mcp.json"}
	if provider == protocol.ProviderClaude {
		paths = append(paths, ".claude/mcp.json")
	}
	seen := make(map[string]struct{})
	for _, rel := range paths {
		info, err := base.Stat(rel)
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxMCPConfigBytes {
			continue
		}
		f, err := base.Open(rel)
		if err != nil {
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(f, maxMCPConfigBytes))
		_ = f.Close()
		if err != nil {
			continue
		}
		var cfg struct {
			MCPServers map[string]struct {
				Disabled bool `json:"disabled"`
			} `json:"mcpServers"`
		}
		if json.Unmarshal(raw, &cfg) != nil {
			continue
		}
		for name, srv := range cfg.MCPServers {
			if strings.TrimSpace(name) == "" || srv.Disabled {
				continue
			}
			seen[name] = struct{}{}
		}
	}
	return len(seen)
}

func enrichContextUsage(u protocol.ContextUsage, defs *protocol.DefinitionsEstimate, now time.Time) protocol.ContextUsage {
	out := u.Clone()
	if out.LastCall != nil && out.CacheTokens == nil {
		if ct, ok := out.LastCall.CacheActiveTokens(); ok {
			out.CacheTokens = protocol.Int64Ptr(ct)
			ts := now.UTC()
			out.CacheTouchedAt = &ts
		}
	}
	if out.Definitions == nil && defs != nil && defs.EstimatedTokens > 0 {
		out.Definitions = defs.Clone()
	}
	return out
}

func enrichTurnUsage(u protocol.TurnUsage, fallbackModel string) protocol.TurnUsage {
	out := u.CloneValue()
	if len(out.Models) == 0 && strings.TrimSpace(fallbackModel) != "" && out.Tokens.HasData() {
		calls := out.Calls
		if calls <= 0 {
			calls = 1
		}
		out.Models = []protocol.ModelUsage{{
			Model:  fallbackModel,
			Role:   "primary",
			Calls:  calls,
			Tokens: out.Tokens.CloneValue(),
		}}
	}
	return out
}

func (e *Engine) recordTurnUsage(sessionID, turnID, model string, usage protocol.TurnUsage) {
	if sessionID == "" || turnID == "" || !usage.HasData() {
		return
	}
	enriched := enrichTurnUsage(usage, model)
	committed, err := e.store.RecordTurnUsage(sessionID, turnID, enriched)
	if errors.Is(err, storage.ErrNotFound) {
		return
	}
	if err != nil {
		slog.Error("save turn usage", "error", err)
		return
	}
	e.publish(committed)
}
