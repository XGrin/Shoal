package pi

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/platform"
	"github.com/XGrin/Shoal/internal/protocol"
)

const (
	maxRPCLineBytes = 64 * 1024 * 1024
)

// permissionGateExtensionJS is loaded explicitly via `--no-extensions -e builtin:mcp -e <file>`
// so Shoal's read-only / ask / workspace-write / full-access permission boundaries are enforced inside
// Pi's native tool_call preflight hook (aligned with T3 Code's hardened workspace-edit, tool-origin,
// and SHA-256 summary checks) before any shell command or file edit executes. Project trust stays
// Pi's to resolve: the gate answers Pi's project_trust event with Shoal's recorded decision.
const permissionGateExtensionJS = `import crypto from "node:crypto";
import fs from "node:fs";
import fsp from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import url from "node:url";

const mode = (process.env.SHOAL_PI_PERM_MODE || "ask").trim().toLowerCase();
const disableTools = (process.env.SHOAL_PI_DISABLE_TOOLS || "").trim() === "1";
const rawRoot = (process.env.SHOAL_PI_WORKSPACE_ROOT || process.cwd()).trim();
const extensionPath = (process.env.SHOAL_PI_EXTENSION_PATH || "").trim();
const readOnlyTools = new Set(["read", "grep", "find", "ls"]);
const fileChangeTools = new Set(["edit", "write"]);
const builtinToolSearchPaths = new Set(["builtin:tool-search", "<builtin:tool-search>"]);

const realpathSyncNative = typeof fs.realpathSync.native === "function" ? fs.realpathSync.native : fs.realpathSync;
const realpathNative = typeof fsp.realpath.native === "function" ? fsp.realpath.native : fsp.realpath;

function pathKey(p) {
  return process.platform === "win32" ? p.toLowerCase() : p;
}

function canonicalPath(target) {
  const abs = path.resolve(target);
  try {
    return realpathSyncNative(abs);
  } catch {
    return abs;
  }
}

function isInside(root, target) {
  const r = pathKey(root);
  const t = pathKey(target);
  const prefix = r.endsWith(path.sep) ? r : r + path.sep;
  return t.startsWith(prefix) && t !== r;
}

// Pi's built-in edit/write normalize these forms before resolving against cwd.
// Leave Windows shell aliases, device paths, and ambiguous names for confirmation.
function resolveEditPath(input, cwd) {
  if (typeof input !== "string") return undefined;
  let target = input.replace(/[\u00A0\u2000-\u200A\u202F\u205F\u3000]/g, " ");
  if (target.startsWith("@")) target = target.slice(1);
  if (target === "~") {
    target = os.homedir();
  } else if (target.startsWith("~/") || (process.platform === "win32" && target.startsWith("~\\"))) {
    target = path.join(os.homedir(), target.slice(2));
  }
  if (target.startsWith("file://")) {
    try {
      target = url.fileURLToPath(target);
    } catch {
      return undefined;
    }
  }
  if (target.length === 0 || target.includes("\0")) return undefined;
  if (process.platform === "win32") {
    if (target.startsWith("/") || target.startsWith("\\") || /^[a-z]:(?![\\/])/i.test(target)) return undefined;
    const segments = target.replace(/^[a-z]:/i, "").split(/[\\/]/);
    if (segments.some((segment) => segment !== "." && segment !== ".." &&
      (/[. ]$/.test(segment) || /[:<>"|?*]/.test(segment) ||
        /^(con|conin\$|conout\$|prn|aux|nul|com[1-9\u00B9\u00B2\u00B3]|lpt[1-9\u00B9\u00B2\u00B3]) *(?:\.|$)/i.test(segment)))) {
      return undefined;
    }
  }
  return path.resolve(cwd, target);
}

async function isWorkspaceEdit(toolName, input, ctxCwd) {
  if (typeof input !== "object" || input === null) return false;
  const hasPath = typeof input.path === "string";
  const hasFilePath = typeof input.file_path === "string";
  if (!hasPath && !hasFilePath) return false;
  if (hasPath && hasFilePath && input.path !== input.file_path) return false;
  const rawTarget = hasPath ? input.path : input.file_path;
  const cwd = typeof ctxCwd === "string" && path.isAbsolute(ctxCwd) ? ctxCwd : rawRoot;
  if (!path.isAbsolute(cwd)) return false;
  try {
    const root = await realpathNative(rawRoot);
    if (pathKey(cwd) !== pathKey(rawRoot) && pathKey(await realpathNative(cwd)) !== pathKey(root)) return false;
    const target = resolveEditPath(rawTarget, cwd);
    if (target === undefined || (!isInside(cwd, target) && !isInside(root, target))) return false;
    let candidate = target;
    for (;;) {
      const real = await realpathNative(candidate).catch((error) => {
        if (toolName === "write" && error?.code === "ENOENT") return undefined;
        throw error;
      });
      if (real !== undefined) {
        if (candidate === target) {
          if (!isInside(root, real)) return false;
          const st = await fsp.stat(real);
          return st.isFile() && st.nlink === 1;
        }
        return (pathKey(real) === pathKey(root) || isInside(root, real)) && (await fsp.stat(real)).isDirectory();
      }
      // A dangling symlink is an existing entry even though realpath returned ENOENT.
      const exists = await fsp.lstat(candidate).then(() => true, (error) => {
        if (error?.code === "ENOENT") return false;
        throw error;
      });
      const parent = path.dirname(candidate);
      if (exists || parent === candidate) return false;
      candidate = parent;
    }
  } catch {
    return false;
  }
}

function summarizeCall(toolName, input) {
  if (input && typeof input === "object") {
    if (typeof input.command === "string" && input.command.trim()) return input.command.trim();
    if (typeof input.path === "string" && input.path.trim()) return input.path.trim();
    if (typeof input.file_path === "string" && input.file_path.trim()) return input.file_path.trim();
  }
  return toolName;
}

// Truncated approval summaries end with the full input's SHA-256 digest so calls differing
// only past the cutoff remain distinct.
function toolInputSummary(input) {
  let text;
  try {
    text = JSON.stringify(input, null, 2) ?? String(input);
  } catch {
    text = String(input);
  }
  if (text.length <= 4000) return text;
  const hash = crypto.createHash("sha256").update(text, "utf16le").digest("hex");
  return text.slice(0, 4000) + "\n... " + (text.length - 4000) +
    " more characters not shown (sha256 " + hash + ")";
}

export default function shoalPermissionGate(pi) {
  const shoalTools = new Set();
  const ownExtCanonical = extensionPath ? canonicalPath(extensionPath) : "";
  for (const {name, description, inputSchema: parameters} of toolDefinitions) {
    shoalTools.add(name);
    pi.registerTool({
      name, label: name, description, parameters,
      async execute(_id, params, signal, _onUpdate, ctx) {
        const value = await ctx.ui.input("shoal:" + name + " " + JSON.stringify(params), undefined, {signal});
        return { content: [{ type: "text", text: value ?? "Shoal tool request cancelled." }], details: {} };
      },
    });
  }

  const hasBuiltinToolSearch = () =>
    typeof pi.getAllTools === "function" &&
    pi.getAllTools().some((t) =>
      t.name === "tool_search" &&
      t.sourceInfo?.source === "builtin" &&
      builtinToolSearchPaths.has(t.sourceInfo?.path ?? ""),
    );
  const isBuiltinTool = (name) => {
    if (typeof pi.getAllTools !== "function") return true;
    return pi.getAllTools().some((t) =>
      t.name === name &&
      t.sourceInfo?.source === "builtin" &&
      (t.sourceInfo.path === "builtin:" + name || t.sourceInfo.path === "<builtin:" + name + ">"),
    );
  };
  const isOwnShoalTool = (name) => {
    if (!shoalTools.has(name)) return false;
    if (!ownExtCanonical || typeof pi.getAllTools !== "function") return true;
    const ownKey = pathKey(ownExtCanonical);
    return pi.getAllTools().some((t) =>
      t.name === name &&
      typeof t.sourceInfo?.path === "string" &&
      pathKey(canonicalPath(t.sourceInfo.path)) === ownKey,
    );
  };

  // Pi asks its command-line extensions first whether to trust the folder.
  // Shoal's recorded decision answers; a trust is remembered in Pi's own
  // trust.json, a decline stays Shoal's alone.
  const projectTrust = (process.env.SHOAL_PI_PROJECT_TRUST || "").trim().toLowerCase();
  pi.on("project_trust", () => {
    if (projectTrust === "trusted") return { trusted: "yes", remember: true };
    if (projectTrust === "declined") return { trusted: "no" };
    return { trusted: "undecided" };
  });

  const rules = new Set();
  pi.on("tool_call", async (event, ctx) => {
    if (disableTools) {
      return { block: true, reason: "Tools are disabled for this isolated Shoal request" };
    }
    if (mode === "full-access") {
      return;
    }
    const rawName = String(event?.toolName || "");
    const tool = rawName.toLowerCase();
    if (isOwnShoalTool(rawName)) {
      return;
    }
    if (rawName === "tool_search" && hasBuiltinToolSearch()) {
      return;
    }
    if (readOnlyTools.has(tool) && isBuiltinTool(rawName)) {
      return;
    }
    if (mode === "read-only") {
      return { block: true, reason: "Blocked by Shoal read-only permission mode" };
    }
    const input = event?.input || {};
    if (
      mode === "workspace-write" &&
      fileChangeTools.has(tool) &&
      isBuiltinTool(rawName) &&
      await isWorkspaceEdit(tool, input, ctx?.cwd)
    ) {
      return;
    }
    if (!ctx?.hasUI || !ctx?.ui?.input) {
      return { block: true, reason: "Approval UI unavailable for Shoal permission gate" };
    }
    const key = JSON.stringify([ctx.cwd, rawName, input]);
    if (rules.has(key)) return;
    const summary = JSON.stringify([rawName, summarizeCall(tool, input), toolInputSummary(input)]);
    const invalid = { block: true, reason: "Invalid Shoal approval response" };
    let answer;
    try {
      const raw = await ctx.ui.input("shoal:approval " + summary, "", {signal: ctx.signal});
      if (typeof raw !== "string") return invalid;
      answer = JSON.parse(raw);
    } catch {
      return invalid;
    }
    if (!answer || typeof answer !== "object" || Array.isArray(answer) ||
        typeof answer.approve !== "boolean" ||
        ![undefined, "", "session"].includes(answer.scope) ||
        (answer.note !== undefined && typeof answer.note !== "string")) return invalid;
    if (!answer.approve) return { block: true, reason: answer.note || rawName + " was declined in Shoal." };
    if (answer.note) return invalid;
    if (answer.scope === "session") rules.add(key);
  });
}
`

var canonicalThinkingOrder = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

// Config configures the Pi Coding Agent RPC adapter (`pi --mode rpc`).
type Config struct {
	Binary string
	Args   []string
}

type piCommandCacheKey struct {
	bin  string
	root string
}

type piCommandCacheEntry struct {
	fetchedAt time.Time
	commands  []protocol.Completion
}

type piCommandCall struct {
	done     chan struct{}
	commands []protocol.Completion
	err      error
}

// Adapter drives Pi via its native JSONL RPC protocol (`pi --mode rpc`),
// mirroring Zeron's Pi harness discovery, model switching, thinking levels, and streaming.
type Adapter struct {
	mu              sync.RWMutex
	cfg             Config
	catalog         harness.ModelCatalogCache
	auth            harness.AuthStatusCache
	commandMu       sync.Mutex
	commandCache    map[piCommandCacheKey]piCommandCacheEntry
	commandInflight map[piCommandCacheKey]*piCommandCall
}

func NewAdapter(cfg Config) *Adapter {
	return &Adapter{cfg: cfg}
}

func (a *Adapter) Provider() protocol.Provider {
	return protocol.ProviderPi
}

func (a *Adapter) BinaryOverride() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg.Binary
}

func (a *Adapter) SetBinaryOverride(path string) {
	a.mu.Lock()
	a.cfg.Binary = strings.TrimSpace(path)
	a.mu.Unlock()
	a.InvalidateCache()
}

func (a *Adapter) InvalidateCache() {
	a.catalog.Invalidate()
	a.auth.Invalidate()
	a.commandMu.Lock()
	a.commandCache = nil
	a.commandMu.Unlock()
}

func (a *Adapter) UpdateAuthState(state protocol.AuthState, label string) {
	a.auth.SetOverride(state, label)
}

func (a *Adapter) ClearExpiredAuth() {
	a.auth.ClearExpiredOverride()
}

func (a *Adapter) resolveBin() string {
	a.mu.RLock()
	override := a.cfg.Binary
	a.mu.RUnlock()
	return harness.ResolveExecutable(override, "SHOAL_PI_BIN", "pi", harness.CommonBinPaths("pi"))
}

// StaticCapabilities reports Pi's static capability flags without spawning a live probe subprocess.
func (a *Adapter) StaticCapabilities() protocol.Capabilities {
	bin := a.resolveBin()
	override := a.BinaryOverride()
	binPath := bin
	if binPath == "" {
		binPath = override
	}
	spec := protocol.ProviderDefaults(protocol.ProviderPi)
	caps := protocol.Capabilities{
		Provider:           protocol.ProviderPi,
		Available:          bin != "",
		BinaryPath:         binPath,
		AuthState:          protocol.AuthUnknown,
		LoginCommand:       spec.LoginCommand,
		LogoutCommand:      spec.LogoutCommand,
		DeviceLoginCommand: spec.DeviceLoginCommand,
		RecommendedVersion: spec.RecommendedVersion,
		Resume:             true,
		Cancel:             true,
		UserQuestions:      true,
		Approvals:          true,
		PermissionModes: []protocol.PermissionMode{
			protocol.PermReadOnly,
			protocol.PermAsk,
			protocol.PermWorkspaceWrite,
			protocol.PermFullAccess,
		},
		Streaming:       true,
		Steering:        true,
		ReasoningEffort: true,
	}
	if bin == "" {
		caps.Detail = "pi binary not found in PATH or SHOAL_PI_BIN"
	}
	return caps
}

func (a *Adapter) Capabilities() protocol.Capabilities {
	bin := a.resolveBin()
	caps := a.StaticCapabilities()
	caps.Version = harness.ProbeBinaryVersion(bin)
	caps.UpdateAvailable = protocol.IsUpdateAvailable(caps.Version, caps.RecommendedVersion)
	if bin == "" {
		return caps
	}
	a.mu.RLock()
	hasCustomArgs := len(a.cfg.Args) > 0
	a.mu.RUnlock()
	if !hasCustomArgs {
		catalog, probedOK := a.catalog.LoadWithStatus(bin, func(ctx context.Context, bin string) ([]protocol.ModelInfo, error) {
			return probePiModels(ctx, bin, nil, nil)
		})
		caps.ModelCatalog = catalog
		if probedOK {
			if len(catalog) > 0 {
				caps.AuthState = protocol.AuthAuthenticated
			} else {
				caps.AuthState = protocol.AuthUnconfigured
			}
		}
	}
	if ov, ok := a.auth.Override(); ok {
		caps.AuthState = ov.State
		caps.AuthLabel = ov.Label
	}
	return caps
}

// probePiModels runs a short-lived `pi --mode rpc --no-session --no-extensions --no-mcp --no-approve`
// to query `get_state` and `get_available_models` for the host's currently configured Pi models.
func probePiModels(ctx context.Context, bin string, customArgs []string, extraEnv []string) ([]protocol.ModelInfo, error) {
	var result []protocol.ModelInfo
	err := probePi(bin, "", customArgs, extraEnv, func(rpc *piRPC) error {
		var err error
		result, err = readPiModels(ctx, rpc)
		return err
	})
	return result, err
}

func probePi(bin, root string, customArgs, extraEnv []string, query func(*piRPC) error) error {
	args := customArgs
	if len(args) == 0 {
		args = []string{"--mode", "rpc", "--no-session", "--no-extensions", "--no-mcp", "--no-approve"}
	}
	dir := strings.TrimSpace(root)
	var tempDir string
	if dir == "" {
		// Never inherit the shoald/desktop daemon's own CWD when probing without a project root.
		var err error
		tempDir, err = os.MkdirTemp("", "shoal-pi-probe-*")
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(tempDir) }()
		dir = tempDir
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = platform.SanitizedEnv(nil, extraEnv)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = harness.NewStderrTail(4096)
	mp, err := platform.StartManagedProcess(cmd)
	if err != nil {
		return err
	}
	defer func() { _ = mp.Shutdown(1500 * time.Millisecond) }()

	rpc := newPiRPC(stdin, stdout)
	defer rpc.Close()
	return query(rpc)
}

func readPiModels(ctx context.Context, rpc *piRPC) ([]protocol.ModelInfo, error) {
	var defaultID, defaultEffort string
	if stateRaw, err := rpc.Call(ctx, map[string]any{"type": "get_state"}); err == nil {
		var st struct {
			Model *struct {
				Provider string `json:"provider"`
				ID       string `json:"id"`
			} `json:"model"`
			ThinkingLevel string `json:"thinkingLevel"`
		}
		if json.Unmarshal(stateRaw, &st) == nil && st.Model != nil {
			defaultID = formatPiModelID(st.Model.Provider, st.Model.ID)
			defaultEffort = strings.TrimSpace(st.ThinkingLevel)
		}
	}

	raw, err := rpc.Call(ctx, map[string]any{"type": "get_available_models"})
	if err != nil {
		return nil, err
	}
	return parsePiModels(raw, defaultID, defaultEffort)
}

func parsePiModels(raw json.RawMessage, defaultID, defaultEffort string) ([]protocol.ModelInfo, error) {
	var resp struct {
		Models []struct {
			ID               string             `json:"id"`
			Name             string             `json:"name"`
			Provider         string             `json:"provider"`
			Reasoning        bool               `json:"reasoning"`
			ThinkingLevelMap map[string]*string `json:"thinkingLevelMap"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	var out []protocol.ModelInfo
	seen := make(map[string]bool)
	for _, m := range resp.Models {
		fullID := formatPiModelID(m.Provider, m.ID)
		if fullID == "" || seen[fullID] {
			continue
		}
		seen[fullID] = true
		display := strings.TrimSpace(m.Name)
		if display == "" {
			display = m.ID
		}
		var efforts []string
		if len(m.ThinkingLevelMap) > 0 {
			for _, lvl := range canonicalThinkingOrder {
				if v, ok := m.ThinkingLevelMap[lvl]; ok && v != nil {
					efforts = append(efforts, lvl)
				}
			}
		} else if m.Reasoning {
			efforts = []string{"low", "medium", "high", "xhigh", "max"}
		}
		defEff := ""
		if fullID == defaultID {
			defEff = defaultEffort
		}
		out = append(out, protocol.ModelInfo{
			ID:                       fullID,
			DisplayName:              display,
			Provider:                 strings.TrimSpace(m.Provider),
			IsDefault:                fullID == defaultID,
			SupportedReasoningEffort: efforts,
			DefaultReasoningEffort:   defEff,
		})
	}
	return out, nil
}

func formatPiModelID(provider, id string) string {
	p := strings.TrimSpace(provider)
	m := strings.TrimSpace(id)
	if m == "" {
		return ""
	}
	if p == "" {
		return m
	}
	return p + "/" + m
}

func splitPiModelID(full string) (provider, modelID string) {
	s := strings.TrimSpace(full)
	if p, m, ok := strings.Cut(s, "/"); ok && p != "" && m != "" {
		return p, m
	}
	return "", s
}

func (a *Adapter) Start(ctx context.Context, opts harness.StartOptions) (harness.Session, error) {
	return a.spawn(ctx, opts, "")
}

func (a *Adapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	if strings.TrimSpace(opts.ProviderSessionID) == "" {
		return nil, fmt.Errorf("pi resume requires provider session id or path")
	}
	return a.spawn(ctx, opts.StartOptions, opts.ProviderSessionID)
}

func normalizePiPermMode(mode protocol.PermissionMode) (protocol.PermissionMode, error) {
	switch mode {
	case "", protocol.PermAsk:
		return protocol.PermAsk, nil
	case protocol.PermWorkspaceWrite, protocol.PermReadOnly, protocol.PermFullAccess:
		return mode, nil
	default:
		return "", fmt.Errorf("pi unsupported permission mode: %q", mode)
	}
}

func writePermissionGateExtension(opts harness.StartOptions) (dir, filePath string, err error) {
	piTools := []harness.ToolDefinition{}
	if !opts.DisableTools {
		if list := opts.PiTools(); len(list) > 0 {
			piTools = list
		}
	}
	definitions, err := json.Marshal(piTools)
	if err != nil {
		return "", "", fmt.Errorf("encode Pi tools: %w", err)
	}
	dir, err = os.MkdirTemp("", "shoal-pi-gate-*")
	if err != nil {
		return "", "", fmt.Errorf("create pi permission gate dir: %w", err)
	}
	filePath = filepath.Join(dir, "shoal-permission-gate.mjs")
	source := "const toolDefinitions = " + string(definitions) + ";\n" + permissionGateExtensionJS
	if err := os.WriteFile(filePath, []byte(source), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return "", "", fmt.Errorf("write pi permission gate extension: %w", err)
	}
	return dir, filePath, nil
}

func piReadOnlyToolsArg(opts harness.StartOptions) string {
	tools := []string{"read", "grep", "find", "ls"}
	for _, tool := range opts.PiTools() {
		tools = append(tools, tool.Name)
	}
	return strings.Join(tools, ",")
}

// piLaunch is how Shoal runs Pi: RPC mode with every discovered extension
// off, so only the built-in MCP support and Shoal's permission gate load, plus
// the environment the gate reads. Project trust is left to Pi's own
// resolution, which the gate answers from SHOAL_PI_PROJECT_TRUST.
func piLaunch(gatePath, resumeSession string, permMode protocol.PermissionMode, opts harness.StartOptions) (args, env []string) {
	wsRoot := opts.CWD
	if wsRoot == "" {
		wsRoot, _ = os.Getwd()
	}
	if opts.DisableTools {
		args = []string{
			"--mode", "rpc",
			"--no-extensions",
			"--no-mcp",
			"--no-tools",
			"--no-skills",
			"--no-prompt-templates",
			"--no-context-files",
			"--no-session",
			"-e", gatePath,
		}
		env = []string{
			"SHOAL_PI_PERM_MODE=" + string(protocol.PermReadOnly),
			"SHOAL_PI_DISABLE_TOOLS=1",
			"SHOAL_PI_WORKSPACE_ROOT=" + wsRoot,
			"SHOAL_PI_EXTENSION_PATH=" + gatePath,
			"SHOAL_PI_PROJECT_TRUST=" + string(protocol.ProjectTrustDeclined),
		}
		return args, env
	}
	args = []string{"--mode", "rpc", "--no-extensions", "-e", "builtin:mcp", "-e", gatePath}
	if resumeSession != "" {
		args = append(args, "--session", resumeSession)
	}
	if permMode == protocol.PermReadOnly {
		args = append(args, "--tools", piReadOnlyToolsArg(opts))
	}
	env = []string{
		"SHOAL_PI_PERM_MODE=" + string(permMode),
		"SHOAL_PI_WORKSPACE_ROOT=" + wsRoot,
		"SHOAL_PI_EXTENSION_PATH=" + gatePath,
	}
	if opts.ProjectTrust != protocol.ProjectTrustUndecided {
		env = append(env, "SHOAL_PI_PROJECT_TRUST="+string(opts.ProjectTrust))
	}
	return args, env
}

func (a *Adapter) spawn(ctx context.Context, opts harness.StartOptions, resumeSession string) (*session, error) {
	bin := a.resolveBin()
	if bin == "" {
		return nil, fmt.Errorf("%w: pi", harness.ErrNotInstalled)
	}
	permMode, err := normalizePiPermMode(opts.PermissionMode)
	if err != nil {
		return nil, err
	}

	a.mu.RLock()
	customArgs := append([]string(nil), a.cfg.Args...)
	a.mu.RUnlock()

	var (
		args      []string
		launchEnv []string
		gateDir   string
		extraEnv  = append([]string(nil), opts.ExtraEnv...)
	)
	if len(customArgs) > 0 {
		args = customArgs
	} else {
		var gatePath string
		gateDir, gatePath, err = writePermissionGateExtension(opts)
		if err != nil {
			return nil, err
		}
		args, launchEnv = piLaunch(gatePath, resumeSession, permMode, opts)
		extraEnv = append(extraEnv, launchEnv...)
	}
	cleanupGate := func() {
		if gateDir != "" {
			_ = os.RemoveAll(gateDir)
		}
	}

	cmd := exec.Command(bin, args...)
	if opts.CWD != "" {
		cmd.Dir = opts.CWD
	}
	cmd.Env = platform.SanitizedEnv(nil, extraEnv)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cleanupGate()
		return nil, fmt.Errorf("pi stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cleanupGate()
		return nil, fmt.Errorf("pi stdout pipe: %w", err)
	}
	stderrTail := harness.NewStderrTail(harness.DefaultStderrCap)
	cmd.Stderr = stderrTail

	mp, err := platform.StartManagedProcess(cmd)
	if err != nil {
		cleanupGate()
		return nil, fmt.Errorf("start pi rpc: %w", err)
	}

	rpc := newPiRPC(stdin, stdout)
	sessCtx, sessCancel := context.WithCancel(ctx)
	s := &session{
		proc:             mp,
		rpc:              rpc,
		stderr:           stderrTail,
		gateDir:          gateDir,
		events:           make(chan harness.Event, 256),
		done:             make(chan struct{}),
		pendingApprovals: make(map[string]struct{}),
		toolArgs:         make(map[string]map[string]any),
		startedBlocks:    make(map[string]bool),
		delegation:       opts.Delegation,
		sessionTools:     opts.SessionTools,
		ctx:              sessCtx,
		cancel:           sessCancel,
	}

	initCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	if opts.RewindCursor != "" {
		if err := rpc.forkBefore(initCtx, opts.RewindCursor); err != nil {
			_ = s.Close()
			return nil, err
		}
	}
	stateRaw, err := rpc.Call(initCtx, map[string]any{"type": "get_state"})
	if err != nil {
		_ = s.Close()
		return nil, s.wrapErr("pi get_state", err)
	}
	var st struct {
		SessionFile   string `json:"sessionFile"`
		SessionID     string `json:"sessionId"`
		ThinkingLevel string `json:"thinkingLevel"`
		Model         *struct {
			Provider string `json:"provider"`
			ID       string `json:"id"`
		} `json:"model"`
	}
	if json.Unmarshal(stateRaw, &st) == nil {
		if st.SessionFile != "" {
			s.sessionRef = st.SessionFile
		} else {
			s.sessionRef = st.SessionID
		}
		if st.Model != nil {
			s.activeModel = formatPiModelID(st.Model.Provider, st.Model.ID)
		}
		s.activeEffort = strings.TrimSpace(st.ThinkingLevel)
	}
	if opts.RewindCursor != "" && (s.sessionRef == "" || s.sessionRef == resumeSession) {
		_ = s.Close()
		return nil, fmt.Errorf("pi fork did not change session")
	}
	if s.sessionRef == "" {
		s.sessionRef = resumeSession
	}

	if opts.Model != "" && opts.Model != s.activeModel {
		if err := s.applyModel(initCtx, opts.Model); err != nil {
			_ = s.Close()
			return nil, err
		}
	}

	if resumeSession == "" {
		s.statsBaselineKnown = true
	} else {
		// Seed pre-resume cumulative session stats so a stats-only resumed turn
		// computes only its own delta instead of billing prior session history.
		if statsRaw, err := rpc.Call(initCtx, map[string]any{"type": "get_session_stats"}); err == nil {
			var stats struct {
				Tokens *piRawUsage `json:"tokens"`
			}
			if json.Unmarshal(statsRaw, &stats) == nil && stats.Tokens != nil && stats.Tokens.hasAny() {
				norm := normalizePiBreakdown(*stats.Tokens)
				s.lastStatsTokens = norm.Clone()
				s.statsBaselineKnown = true
			}
		}
	}

	// consumeLoop is the sole sender and closer of s.events, eliminating any send-on-closed race.
	go s.consumeLoop()
	return s, nil
}

type session struct {
	proc         *platform.ManagedProcess
	rpc          *piRPC
	stderr       *harness.StderrTail
	gateDir      string
	sessionRef   string
	events       chan harness.Event
	done         chan struct{}
	delegation   *harness.DelegationTools
	sessionTools *harness.SessionTools
	ctx          context.Context
	cancel       context.CancelFunc
	delegationWG sync.WaitGroup

	mu                       sync.Mutex
	activeModel              string
	activeEffort             string
	turnActive               bool
	cancelRequested          bool
	pendingSteers            int
	turnSeq                  int64
	usageTurnID              string
	msgSeq                   int64
	lastErrMsg               string
	lastStopReason           string
	activeCompactionID       string
	nextCompactionSeq        atomic.Int64
	retryActive              bool
	lastCall                 *protocol.TokenBreakdown
	lastCacheTokens          *int64
	lastCacheTouched         *time.Time
	turnUsageCalls           int
	turnUsageTokens          protocol.TokenBreakdown
	turnUsageModels          map[string]*piModelAcc
	turnUsageModelOrder      []string
	turnUsageByMsg           bool
	statsBaselineKnown       bool
	lastStatsTokens          *protocol.TokenBreakdown
	turnStats                map[string]*piTurnStats
	turnStatsOrder           []string
	lastStartedTurnID        string
	pendingFinalStats        chan struct{}
	pendingFinalStatsCount   int
	statsTimeoutOverride     time.Duration
	statsWaitTimeoutOverride time.Duration
	activeStatsSeq           uint64
	activeStatsCancel        context.CancelFunc
	activeStatsKind          piStatsKind
	activeStatsTurnID        string
	pendingApprovals         map[string]struct{}
	toolArgs                 map[string]map[string]any
	startedBlocks            map[string]bool
	closed                   bool
}

func (s *session) ProviderSessionID() string    { return s.sessionRef }
func (s *session) Events() <-chan harness.Event { return s.events }

func (s *session) statsQueryTimeout() time.Duration {
	if s.statsTimeoutOverride > 0 {
		return s.statsTimeoutOverride
	}
	return time.Second
}

func (s *session) statsWaitTimeout() time.Duration {
	if s.statsWaitTimeoutOverride > 0 {
		return s.statsWaitTimeoutOverride
	}
	return s.statsQueryTimeout() + 200*time.Millisecond
}

func (s *session) applyModel(ctx context.Context, fullModel string) error {
	prov, mid := splitPiModelID(fullModel)
	if prov == "" || mid == "" {
		return nil
	}
	if _, err := s.rpc.Call(ctx, map[string]any{
		"type":     "set_model",
		"provider": prov,
		"modelId":  mid,
	}); err != nil {
		return s.wrapErr("pi set_model", err)
	}
	s.mu.Lock()
	if !strings.EqualFold(s.activeModel, fullModel) {
		s.lastCall = nil
		s.lastCacheTokens = nil
		s.lastCacheTouched = nil
	}
	s.activeModel = fullModel
	// Pi resets thinking level to the newly selected model's default; invalidate cached effort
	// so the next Prompt always applies the requested level explicitly.
	s.activeEffort = ""
	s.mu.Unlock()
	return nil
}

func (s *session) Prompt(ctx context.Context, input harness.PromptInput) error {
	// Wait briefly for the previous turn's final get_session_stats to settle before
	// switching models or sending the next prompt, so Turn N's stats stay under Turn N's
	// model and Turn N+1 starts with a confirmed boundary baseline.
	s.mu.Lock()
	waitStats := s.pendingFinalStats
	waitTimeout := s.statsWaitTimeout()
	s.mu.Unlock()
	if waitStats != nil {
		timer := time.NewTimer(waitTimeout)
		select {
		case <-waitStats:
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
		timer.Stop()
	}

	if mdl := strings.TrimSpace(input.Model); mdl != "" {
		s.mu.Lock()
		cur := s.activeModel
		s.mu.Unlock()
		if !strings.EqualFold(mdl, cur) {
			if err := s.applyModel(ctx, mdl); err != nil {
				return err
			}
		}
	}
	if eff := strings.ToLower(strings.TrimSpace(input.ReasoningEffort)); eff != "" {
		s.mu.Lock()
		curEff := s.activeEffort
		s.mu.Unlock()
		if eff != curEff {
			if _, err := s.rpc.Call(ctx, map[string]any{
				"type":  "set_thinking_level",
				"level": eff,
			}); err != nil {
				return s.wrapErr("pi set_thinking_level", err)
			}
			effective := eff
			// Read back Pi's effective (possibly clamped) thinkingLevel so future turns never drift.
			if stateRaw, err := s.rpc.Call(ctx, map[string]any{"type": "get_state"}); err == nil {
				var st struct {
					ThinkingLevel string `json:"thinkingLevel"`
				}
				if json.Unmarshal(stateRaw, &st) == nil && strings.TrimSpace(st.ThinkingLevel) != "" {
					effective = strings.ToLower(strings.TrimSpace(st.ThinkingLevel))
				}
			}
			s.mu.Lock()
			s.activeEffort = effective
			s.mu.Unlock()
		}
	}

	s.mu.Lock()
	s.turnSeq++
	s.usageTurnID = input.TurnID
	s.msgSeq = 0
	s.turnActive = true
	s.cancelRequested = false
	s.pendingSteers = 0
	s.toolArgs = make(map[string]map[string]any)
	s.startedBlocks = make(map[string]bool)
	s.lastErrMsg = ""
	s.lastStopReason = ""
	s.activeCompactionID = ""
	s.retryActive = false
	s.turnUsageCalls = 0
	s.turnUsageTokens = protocol.TokenBreakdown{}
	s.turnUsageModels = nil
	s.turnUsageModelOrder = nil
	s.turnUsageByMsg = false
	s.beginTurnStatsLocked(input.TurnID)
	s.mu.Unlock()

	params := map[string]any{"type": "prompt", "message": input.AgentText()}
	var images []map[string]any
	for _, f := range input.Images {
		images = append(images, map[string]any{"type": "image", "data": f.Data, "mimeType": f.MIME})
	}
	if len(images) > 0 {
		params["images"] = images
	}
	if _, err := s.rpc.Call(ctx, params); err != nil {
		s.mu.Lock()
		s.turnActive = false
		if ts := s.turnStats[input.TurnID]; ts != nil {
			ts.settled = true
		}
		s.mu.Unlock()
		return s.wrapErr("pi prompt", err)
	}
	if input.RecordCursor != nil {
		input.RecordCursor(fmt.Sprintf("%x", sha256.Sum256([]byte(input.AgentText()))))
	}
	return nil
}

// Steer sends a Pi RPC steer command for the active turn.
//
// Pi's RPC steer handler calls _queueSteer without rejecting non-streaming state:
// once Pi acknowledges the steer RPC with success, the message is queued and any
// steer not consumed before agent_end is drained at the start of the next run by
// pi-agent-core (agent-loop.js "Check for steering messages at start"). Returning
// SteerInjected unconditionally on RPC success prevents the Engine/UI from
// re-sending the same text via turn.start.
//
// Errors returned by Pi's steer RPC come from non-queueable extension commands or
// input handler failures, so they are surfaced directly unless the tracked turn
// has already ended (!stillActive).
func (s *session) Steer(ctx context.Context, input harness.PromptInput) (harness.SteerOutcome, error) {
	s.mu.Lock()
	if !s.turnActive || s.closed || s.cancelRequested {
		s.mu.Unlock()
		return harness.SteerPromptRequired, nil
	}
	turnSeq := s.turnSeq
	s.pendingSteers++
	s.mu.Unlock()

	params := map[string]any{
		"type":    "steer",
		"message": input.AgentText(),
	}
	var images []map[string]any
	for _, f := range input.Images {
		images = append(images, map[string]any{"type": "image", "data": f.Data, "mimeType": f.MIME})
	}
	if len(images) > 0 {
		params["images"] = images
	}

	if _, err := s.rpc.Call(ctx, params); err != nil {
		s.mu.Lock()
		if s.turnSeq == turnSeq && s.pendingSteers > 0 {
			s.pendingSteers--
		}
		stillActive := s.turnActive && !s.closed && s.turnSeq == turnSeq
		s.mu.Unlock()
		if !stillActive {
			return harness.SteerPromptRequired, nil
		}
		return "", s.wrapErr("pi steer", err)
	}

	// Once Pi acknowledges the steer RPC with success, the steer has been accepted
	// even if agent_end races ahead and clears turnActive before this goroutine resumes.
	return harness.SteerInjected, nil
}

func (s *session) Cancel(ctx context.Context) error {
	s.mu.Lock()
	s.cancelRequested = true
	s.mu.Unlock()
	_, err := s.rpc.Call(ctx, map[string]any{"type": "abort"})
	return err
}

func (s *session) RespondApproval(ctx context.Context, correlationID string, approve bool) error {
	return s.RespondScoped(ctx, correlationID, approve, protocol.ApprovalAnswer{})
}
func (s *session) RespondScoped(ctx context.Context, correlationID string, approve bool, answer protocol.ApprovalAnswer) error {
	s.mu.Lock()
	_, ok := s.pendingApprovals[correlationID]
	if ok {
		delete(s.pendingApprovals, correlationID)
	}
	s.mu.Unlock()
	if !ok {
		return harness.ErrApprovalUnknown
	}
	value, _ := json.Marshal(map[string]any{"approve": approve, "scope": answer.Scope, "note": answer.Note})
	return s.rpc.Send(ctx, map[string]any{
		"value":     string(value),
		"type":      "extension_ui_response",
		"id":        correlationID,
		"confirmed": approve,
	})
}

func (s *session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.done)
	cancel := s.cancel
	gateDir := s.gateDir
	s.gateDir = ""
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	_ = s.rpc.Close()
	err := s.proc.Shutdown(1500 * time.Millisecond)
	s.delegationWG.Wait()
	if gateDir != "" {
		_ = os.RemoveAll(gateDir)
	}
	return err
}

// emit must ONLY be called from consumeLoop so s.events has a single sender and closer,
// and blocks cleanly on s.done rather than silently dropping approvals or terminal events.
func (s *session) emit(ev harness.Event) {
	select {
	case s.events <- ev:
	case <-s.done:
	}
}

func (s *session) wrapErr(op string, err error) error {
	if tail := s.stderr.String(); tail != "" {
		return fmt.Errorf("%s: %w (stderr: %s)", op, err, tail)
	}
	return fmt.Errorf("%s: %w", op, err)
}

// Keep the stdout consumer free to drain events while Pi computes its stats.
// Final agent_end requests are queued in order so consecutive turns never drop a
// turn's final delta; mid-turn toolUse refreshes coalesce when idle.
func (s *session) usageLoop(ctx context.Context, requests <-chan piStatsRequest, done chan<- struct{}) {
	defer close(done)
	defer func() {
		s.mu.Lock()
		s.pendingFinalStatsCount = 0
		if s.pendingFinalStats != nil {
			close(s.pendingFinalStats)
			s.pendingFinalStats = nil
		}
		s.mu.Unlock()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case req := <-requests:
			s.mu.Lock()
			if s.skipStaleStatsRequestLocked(req) {
				if req.kind == piStatsAgentEnd {
					s.finishPendingFinalStatsLocked()
				}
				s.mu.Unlock()
				continue
			}
			query, cancel := context.WithTimeout(ctx, s.statsQueryTimeout())
			s.activeStatsSeq++
			mySeq := s.activeStatsSeq
			s.activeStatsCancel = cancel
			s.activeStatsKind = req.kind
			s.activeStatsTurnID = req.turnID
			s.mu.Unlock()

			data, err := s.rpc.Call(query, map[string]any{"type": "get_session_stats"})
			var stats struct {
				Usage  protocol.ContextUsage `json:"contextUsage"`
				Tokens *piRawUsage           `json:"tokens"`
			}
			validResp := err == nil && json.Unmarshal(data, &stats) == nil
			var ctxUsage protocol.ContextUsage
			var fallbackTurnUsage *protocol.TurnUsage
			s.mu.Lock()
			if s.activeStatsSeq == mySeq {
				s.activeStatsCancel = nil
				s.activeStatsTurnID = ""
			}
			if validResp {
				ctxUsage, fallbackTurnUsage = s.applySessionStatsLocked(req, stats)
			} else {
				s.handleFailedSessionStatsLocked(req)
			}
			if req.kind == piStatsAgentEnd {
				s.finishPendingFinalStatsLocked()
			}
			s.mu.Unlock()
			cancel()
			if !validResp {
				continue
			}
			if ctxUsage.Valid() {
				select {
				case <-ctx.Done():
					return
				case s.events <- harness.Event{Kind: harness.EventContextUsage, Usage: ctxUsage, UsageTurnID: req.turnID}:
				}
			}
			if fallbackTurnUsage != nil && fallbackTurnUsage.HasData() {
				select {
				case <-ctx.Done():
					return
				case s.events <- harness.Event{Kind: harness.EventTurnUsage, TurnUsage: fallbackTurnUsage, UsageTurnID: req.turnID}:
				}
			}
		}
	}
}

func (s *session) consumeLoop() {
	defer func() {
		if s.cancel != nil {
			s.cancel()
		}
		close(s.events)
	}()
	requests := make(chan piStatsRequest, 8)
	done := make(chan struct{})
	ctx, stop := context.WithCancel(s.ctx)
	go s.usageLoop(ctx, requests, done)
	defer func() { stop(); <-done }()
	s.emit(harness.Event{Kind: harness.EventSessionReady, ProviderSessionID: s.sessionRef})
	// Compaction can follow agent_end even after the next prompt was submitted.
	// Associate it with the last agent that actually started on stdout.
	var lastAgent string
	for raw := range s.rpc.Events() {
		var env struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(raw, &env) != nil {
			continue
		}
		switch env.Type {
		case "agent_start":
			s.mu.Lock()
			lastAgent = s.usageTurnID
			s.mu.Unlock()
		case "message_start":
			s.handleMessageStart(raw)
		case "message_update":
			s.clearRetry()
			s.handleMessageUpdate(raw)
		case "tool_execution_start":
			s.clearRetry()
			s.handleToolStart(raw)
		case "tool_execution_update":
			s.handleToolUpdate(raw)
		case "tool_execution_end":
			s.handleToolEnd(raw)
		case "extension_ui_request":
			s.handleExtensionUIRequest(raw)
		case "compaction_start", "auto_compaction_start":
			s.handleCompactionStart(raw)
		case "auto_retry_start", "summarization_retry_scheduled":
			s.handleRetryStart(raw)
		case "auto_retry_end", "summarization_retry_finished":
			s.handleRetryEnd(raw)
		case "message_end":
			if tu, turnID := s.recordMessageEndUsage(raw); tu != nil && tu.HasData() {
				s.emit(harness.Event{Kind: harness.EventTurnUsage, TurnUsage: tu, UsageTurnID: turnID})
			}
			var end struct {
				Message struct {
					StopReason string `json:"stopReason"`
				} `json:"message"`
			}
			if json.Unmarshal(raw, &end) != nil || end.Message.StopReason != "toolUse" {
				continue
			}
			fallthrough
		case "agent_end", "compaction_end", "auto_compaction_end":
			s.mu.Lock()
			id := s.usageTurnID
			kind := piStatsToolUse
			switch env.Type {
			case "agent_end":
				lastAgent = id
				kind = piStatsAgentEnd
				if ts := s.turnStats[id]; ts != nil {
					ts.ended = true
				}
				// Abort any in-flight mid-turn toolUse stats query so this turn's final
				// get_session_stats does not queue behind stale tool-use refreshes.
				if s.activeStatsCancel != nil && s.activeStatsKind == piStatsToolUse {
					s.activeStatsCancel()
				}
				s.pendingFinalStatsCount++
				if s.pendingFinalStats == nil {
					s.pendingFinalStats = make(chan struct{})
				}
			case "compaction_end", "auto_compaction_end":
				kind = piStatsCompaction
				if lastAgent != "" {
					id = lastAgent
				}
			}
			s.mu.Unlock()
			req := piStatsRequest{turnID: id, kind: kind}
			if kind == piStatsToolUse {
				// Non-final mid-turn refresh is best-effort and never blocks or evicts a final stats request.
				select {
				case requests <- req:
				default:
				}
			} else {
				select {
				case requests <- req:
				case <-ctx.Done():
				}
			}
			if env.Type == "agent_end" {
				s.handleAgentEnd(raw)
			} else if env.Type == "compaction_end" || env.Type == "auto_compaction_end" {
				s.handleCompactionEnd(raw)
			}
		}
	}

	s.mu.Lock()
	wasActive := s.turnActive
	wasCancel := s.cancelRequested
	s.turnActive = false
	closed := s.closed
	s.mu.Unlock()
	if wasActive && !closed {
		if wasCancel {
			s.emit(harness.Event{Kind: harness.EventTurnCancelled})
			return
		}
		msg := "pi process exited unexpectedly"
		if rerr := s.rpc.ReadError(); rerr != nil {
			msg = "pi rpc stream error: " + rerr.Error()
		}
		if tail := s.stderr.Drain(s.proc.Done(), harness.DefaultStderrDrainTimeout); tail != "" {
			msg += ": " + tail
		}
		s.emit(harness.Event{Kind: harness.EventTurnFailed, Error: msg})
	}
}

func (s *session) handleMessageStart(raw json.RawMessage) {
	var msg struct {
		Message struct {
			Role string `json:"role"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return
	}
	if msg.Message.Role == "user" {
		s.mu.Lock()
		if s.pendingSteers > 0 {
			s.pendingSteers--
			s.msgSeq++
		}
		s.mu.Unlock()
		return
	}
	if msg.Message.Role == "" || msg.Message.Role == "assistant" {
		s.mu.Lock()
		s.msgSeq++
		s.mu.Unlock()
	}
}

func (s *session) handleMessageUpdate(raw json.RawMessage) {
	var msg struct {
		AssistantMessageEvent struct {
			Type         string `json:"type"`
			ContentIndex int    `json:"contentIndex"`
			Delta        string `json:"delta"`
			Content      string `json:"content"`
			Reason       string `json:"reason"`
			Error        *struct {
				ErrorMessage string `json:"errorMessage"`
			} `json:"error"`
		} `json:"assistantMessageEvent"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return
	}
	ev := msg.AssistantMessageEvent
	s.mu.Lock()
	if s.msgSeq == 0 {
		s.msgSeq = 1
	}
	turnSeq := s.turnSeq
	msgSeq := s.msgSeq
	s.mu.Unlock()

	msgItemID := fmt.Sprintf("pi-msg-%d-%d-%d", turnSeq, msgSeq, ev.ContentIndex)
	thinkItemID := fmt.Sprintf("pi-think-%d-%d-%d", turnSeq, msgSeq, ev.ContentIndex)

	switch ev.Type {
	case "thinking_delta":
		if ev.Delta == "" {
			return
		}
		s.mu.Lock()
		started := s.startedBlocks[thinkItemID]
		if !started && strings.TrimSpace(ev.Delta) == "" {
			s.mu.Unlock()
			return
		}
		s.startedBlocks[thinkItemID] = true
		s.mu.Unlock()
		s.emit(harness.Event{Kind: harness.EventThinkingDelta, ItemID: thinkItemID, Text: ev.Delta})
	case "thinking_end":
		s.mu.Lock()
		started := s.startedBlocks[thinkItemID]
		s.mu.Unlock()
		if strings.TrimSpace(ev.Content) != "" || started {
			s.emit(harness.Event{Kind: harness.EventThinkingCompleted, ItemID: thinkItemID, Text: strings.TrimSpace(ev.Content)})
		}
	case "text_delta":
		if ev.Delta == "" {
			return
		}
		s.mu.Lock()
		started := s.startedBlocks[msgItemID]
		if !started && strings.TrimSpace(ev.Delta) == "" {
			s.mu.Unlock()
			return
		}
		s.startedBlocks[msgItemID] = true
		s.mu.Unlock()
		s.emit(harness.Event{Kind: harness.EventMessageDelta, ItemID: msgItemID, Text: ev.Delta})
	case "text_end":
		s.mu.Lock()
		started := s.startedBlocks[msgItemID]
		s.mu.Unlock()
		if strings.TrimSpace(ev.Content) != "" || started {
			s.emit(harness.Event{Kind: harness.EventMessageCompleted, ItemID: msgItemID, Text: ev.Content})
		}
	case "error":
		s.mu.Lock()
		s.lastStopReason = ev.Reason
		if ev.Error != nil && ev.Error.ErrorMessage != "" {
			s.lastErrMsg = ev.Error.ErrorMessage
		}
		s.mu.Unlock()
	}
}

func (s *session) handleToolStart(raw json.RawMessage) {
	var msg struct {
		ToolCallID string         `json:"toolCallId"`
		ToolName   string         `json:"toolName"`
		Args       map[string]any `json:"args"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.ToolCallID == "" {
		return
	}
	if len(msg.Args) > 0 {
		cp := make(map[string]any, len(msg.Args))
		for k, v := range msg.Args {
			cp[k] = v
		}
		s.mu.Lock()
		if s.toolArgs == nil {
			s.toolArgs = make(map[string]map[string]any)
		}
		s.toolArgs[msg.ToolCallID] = cp
		s.mu.Unlock()
	}
	info := buildPiToolInfo(msg.ToolCallID, msg.ToolName, msg.Args, "", "running")
	s.emit(harness.Event{Kind: harness.EventToolStarted, ItemID: msg.ToolCallID, Tool: info})
}

func (s *session) handleToolUpdate(raw json.RawMessage) {
	var msg struct {
		ToolCallID    string         `json:"toolCallId"`
		ToolName      string         `json:"toolName"`
		Args          map[string]any `json:"args"`
		PartialResult any            `json:"partialResult"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.ToolCallID == "" {
		return
	}
	args := msg.Args
	s.mu.Lock()
	if len(args) > 0 {
		if s.toolArgs == nil {
			s.toolArgs = make(map[string]map[string]any)
		}
		s.toolArgs[msg.ToolCallID] = args
	} else {
		args = s.toolArgs[msg.ToolCallID]
	}
	s.mu.Unlock()
	info := buildPiToolInfo(msg.ToolCallID, msg.ToolName, args, extractPiToolOutput(msg.PartialResult), "running")
	s.emit(harness.Event{Kind: harness.EventToolUpdated, ItemID: msg.ToolCallID, Tool: info})
}

func (s *session) handleToolEnd(raw json.RawMessage) {
	var msg struct {
		ToolCallID string `json:"toolCallId"`
		ToolName   string `json:"toolName"`
		Result     any    `json:"result"`
		IsError    bool   `json:"isError"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.ToolCallID == "" {
		return
	}
	s.mu.Lock()
	args := s.toolArgs[msg.ToolCallID]
	delete(s.toolArgs, msg.ToolCallID)
	// Advance msgSeq after tool execution so any subsequent assistant reply always creates a
	// new timeline item ordered AFTER the tool call even if a Pi build omits message_start.
	s.msgSeq++
	s.mu.Unlock()
	status := "completed"
	if msg.IsError {
		status = "failed"
	}
	info := buildPiToolInfo(msg.ToolCallID, msg.ToolName, args, extractPiToolOutput(msg.Result), status)
	if !msg.IsError {
		info.AddedLines = piAddedLines(msg.ToolName, args, msg.Result)
	}
	s.emit(harness.Event{Kind: harness.EventToolCompleted, ItemID: msg.ToolCallID, Tool: info})
}

func (s *session) handleExtensionUIRequest(raw json.RawMessage) {
	var req struct {
		ID      string `json:"id"`
		Method  string `json:"method"`
		Title   string `json:"title"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &req) != nil || req.ID == "" {
		return
	}
	if req.Method == "input" && strings.HasPrefix(req.Title, "shoal:approval ") {
		rawInput := strings.TrimPrefix(req.Title, "shoal:approval ")
		var args []string
		if json.Unmarshal([]byte(rawInput), &args) == nil && len(args) == 3 {
			name, cmd := args[0], args[1]
			s.mu.Lock()
			s.pendingApprovals[req.ID] = struct{}{}
			s.mu.Unlock()
			s.emit(harness.Event{
				Kind: harness.EventApprovalRequested,
				Approval: &harness.ApprovalRequest{
					CorrelationID: req.ID, ToolName: name, Command: cmd,
					ApprovalOptions: protocol.ApprovalOptions{Agent: "Pi", Details: args[2], Session: true, CanNote: true, NativeNote: true},
				},
			})
			return
		}
	}
	if req.Method == "input" && s.sessionTools != nil && strings.HasPrefix(req.Title, "shoal:shoal_ask_user ") {
		s.emit(harness.QuestionEvent(json.RawMessage(strings.TrimPrefix(req.Title, "shoal:shoal_ask_user ")), func(q protocol.UserQuestion) error {
			value, _ := json.Marshal(map[string]any{"status": q.Status, "answers": harness.AnswerValues(q)})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return s.rpc.Send(ctx, map[string]any{"type": "extension_ui_response", "id": req.ID, "value": string(value)})
		}))
		return
	}
	if req.Method == "input" && (s.delegation != nil || s.sessionTools != nil) {
		if name, args, found := strings.Cut(req.Title, " "); found && strings.HasPrefix(name, "shoal:shoal_") {
			s.mu.Lock()
			if !s.closed {
				s.delegationWG.Add(1)
				go func(id, name, args string) {
					defer s.delegationWG.Done()
					s.handleShoalToolRequest(id, name, args)
				}(req.ID, name, args)
			}
			s.mu.Unlock()
			return
		}
	}
	switch req.Method {
	case "confirm":
		s.mu.Lock()
		s.pendingApprovals[req.ID] = struct{}{}
		s.mu.Unlock()
		toolName := "Pi"
		cmdStr := req.Title
		risk := "medium"
		lowerTitle := strings.ToLower(strings.TrimSpace(req.Title))
		switch {
		case strings.HasPrefix(lowerTitle, "bash:"):
			toolName = "Command"
			cmdStr = strings.TrimSpace(req.Title[len("bash:"):])
			risk = "high"
		case strings.HasPrefix(lowerTitle, "powershell:"):
			toolName = "Command"
			cmdStr = strings.TrimSpace(req.Title[len("powershell:"):])
			risk = "high"
		case strings.HasPrefix(lowerTitle, "edit:"):
			toolName = "File edit"
			cmdStr = strings.TrimSpace(req.Title[len("edit:"):])
		case strings.HasPrefix(lowerTitle, "write:"):
			toolName = "File edit"
			cmdStr = strings.TrimSpace(req.Title[len("write:"):])
		}
		s.emit(harness.Event{
			Kind: harness.EventApprovalRequested,
			Approval: &harness.ApprovalRequest{
				CorrelationID: req.ID,
				ToolName:      toolName,
				Command:       cmdStr,
				Reason:        req.Message,
				Risk:          risk,
			},
		})
	case "select", "input", "editor":
		// Headless Shoal does not render arbitrary extension TUI dialogs yet; cancel immediately
		// so the Pi agent never deadlocks waiting for a response.
		sendCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = s.rpc.Send(sendCtx, map[string]any{
			"type":      "extension_ui_response",
			"id":        req.ID,
			"cancelled": true,
		})
		cancel()
	}
}

func (s *session) clearRetry() {
	s.mu.Lock()
	had := s.retryActive
	s.retryActive = false
	s.mu.Unlock()
	if had {
		s.emit(harness.Event{Kind: harness.EventModelRetryCleared})
	}
}

func (s *session) handleCompactionStart(raw json.RawMessage) {
	var msg struct {
		ID           string `json:"id"`
		CompactionID string `json:"compactionId"`
		Reason       string `json:"reason"`
		TokensBefore *int64 `json:"tokensBefore"`
	}
	_ = json.Unmarshal(raw, &msg)

	cid := strings.TrimSpace(msg.CompactionID)
	if cid == "" {
		cid = strings.TrimSpace(msg.ID)
	}
	if cid == "" {
		cid = fmt.Sprintf("pi-compact-%d", s.nextCompactionSeq.Add(1))
	}
	s.mu.Lock()
	s.activeCompactionID = cid
	s.mu.Unlock()

	s.emit(harness.Event{
		Kind:   harness.EventCompactionStarted,
		ItemID: cid,
		Compaction: &harness.CompactionInfo{
			CompactionID: cid,
			Status:       protocol.CompactionRunning,
			Reason:       strings.TrimSpace(msg.Reason),
			TokensBefore: msg.TokensBefore,
		},
	})
}

func (s *session) handleCompactionEnd(raw json.RawMessage) {
	var msg struct {
		ID           string `json:"id"`
		CompactionID string `json:"compactionId"`
		Reason       string `json:"reason"`
		Aborted      bool   `json:"aborted"`
		WillRetry    bool   `json:"willRetry"`
		ErrorMessage string `json:"errorMessage"`
		Error        string `json:"error"`
		Summary      string `json:"summary"`
		TokensBefore *int64 `json:"tokensBefore"`
		TokensAfter  *int64 `json:"tokensAfter"`
		Result       *struct {
			Summary              string `json:"summary"`
			TokensBefore         *int64 `json:"tokensBefore"`
			EstimatedTokensAfter *int64 `json:"estimatedTokensAfter"`
			TokensAfter          *int64 `json:"tokensAfter"`
		} `json:"result"`
	}
	_ = json.Unmarshal(raw, &msg)

	s.mu.Lock()
	cid := strings.TrimSpace(msg.CompactionID)
	if cid == "" {
		cid = strings.TrimSpace(msg.ID)
	}
	if cid == "" {
		cid = s.activeCompactionID
	}
	if cid == "" {
		cid = fmt.Sprintf("pi-compact-%d", s.nextCompactionSeq.Add(1))
	}
	s.activeCompactionID = ""
	s.mu.Unlock()

	summary := strings.TrimSpace(msg.Summary)
	before := msg.TokensBefore
	after := msg.TokensAfter
	if msg.Result != nil {
		if summary == "" {
			summary = strings.TrimSpace(msg.Result.Summary)
		}
		if before == nil {
			before = msg.Result.TokensBefore
		}
		if after == nil {
			after = msg.Result.EstimatedTokensAfter
		}
		if after == nil {
			after = msg.Result.TokensAfter
		}
	}
	errMsg := strings.TrimSpace(msg.ErrorMessage)
	if errMsg == "" {
		errMsg = strings.TrimSpace(msg.Error)
	}
	status := protocol.CompactionCompleted
	switch {
	case msg.Aborted:
		status = protocol.CompactionCancelled
	case errMsg != "":
		status = protocol.CompactionFailed
	}

	s.emit(harness.Event{
		Kind:   harness.EventCompactionCompleted,
		ItemID: cid,
		Compaction: &harness.CompactionInfo{
			CompactionID: cid,
			Status:       status,
			Reason:       strings.TrimSpace(msg.Reason),
			Summary:      summary,
			TokensBefore: before,
			TokensAfter:  after,
			Error:        errMsg,
		},
	})
}

func (s *session) handleRetryStart(raw json.RawMessage) {
	var msg struct {
		Attempt      int    `json:"attempt"`
		MaxAttempts  int    `json:"maxAttempts"`
		DelayMS      int64  `json:"delayMs"`
		RetryAfterMS int64  `json:"retryAfterMs"`
		ErrorMessage string `json:"errorMessage"`
		Error        string `json:"error"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return
	}
	if msg.Attempt <= 0 {
		msg.Attempt = 1
	}
	delayMS := msg.DelayMS
	if delayMS <= 0 {
		delayMS = msg.RetryAfterMS
	}
	errMsg := strings.TrimSpace(msg.ErrorMessage)
	if errMsg == "" {
		errMsg = strings.TrimSpace(msg.Error)
	}
	s.mu.Lock()
	s.retryActive = true
	s.mu.Unlock()
	s.emit(harness.Event{
		Kind: harness.EventModelRetry,
		Retry: &harness.RetryInfo{
			Attempt:     msg.Attempt,
			MaxAttempts: msg.MaxAttempts,
			DelayMS:     delayMS,
			Error:       errMsg,
		},
	})
}

func (s *session) handleRetryEnd(_ json.RawMessage) {
	s.clearRetry()
}

func (s *session) handleAgentEnd(raw json.RawMessage) {
	s.clearRetry()
	var msg struct {
		Messages []struct {
			Role         string `json:"role"`
			StopReason   string `json:"stopReason"`
			ErrorMessage string `json:"errorMessage"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(raw, &msg)

	s.mu.Lock()
	wasCancel := s.cancelRequested
	stopReason := s.lastStopReason
	errMsg := s.lastErrMsg
	s.turnActive = false
	s.cancelRequested = false
	s.pendingSteers = 0
	s.mu.Unlock()

	for i := len(msg.Messages) - 1; i >= 0; i-- {
		if msg.Messages[i].Role == "assistant" {
			if msg.Messages[i].StopReason != "" {
				stopReason = msg.Messages[i].StopReason
			}
			if msg.Messages[i].ErrorMessage != "" {
				errMsg = msg.Messages[i].ErrorMessage
			}
			break
		}
	}

	if wasCancel || stopReason == "aborted" {
		s.emit(harness.Event{Kind: harness.EventTurnCancelled})
		return
	}
	if stopReason == "error" || errMsg != "" {
		if errMsg == "" {
			errMsg = "pi turn failed"
		}
		s.emit(harness.Event{Kind: harness.EventTurnFailed, Error: errMsg})
		return
	}
	s.emit(harness.Event{Kind: harness.EventTurnCompleted})
}

func buildPiToolInfo(id, name string, args map[string]any, output, status string) *harness.ToolInfo {
	lower := strings.ToLower(strings.TrimSpace(name))
	cat := "Search"
	displayName := cat
	switch lower {
	case "bash", "shell":
		cat = "Shell"
		displayName = cat
	case "read":
		cat = "Read"
		displayName = cat
	case "edit", "write":
		cat = "Edit"
		displayName = cat
	case "shoal_subagents_start", "shoal_subagents_start_many":
		cat = "Delegation"
		displayName = lower
	case "shoal_models_list", "shoal_agents_list":
		displayName = lower
	default:
		if harness.IsSessionTool(lower) {
			cat = "Sessions"
			displayName = lower
		}
	}
	cmdStr, _ := args["command"].(string)
	pathStr, _ := args["path"].(string)
	if pathStr == "" {
		pathStr, _ = args["file_path"].(string)
	}
	patternStr, _ := args["pattern"].(string)
	if patternStr == "" {
		patternStr, _ = args["query"].(string)
	}
	if patternStr == "" {
		patternStr, _ = args["session_id"].(string)
	}
	if patternStr == "" {
		patternStr, _ = args["project"].(string)
	}
	if patternStr == "" {
		patternStr, _ = args["provider"].(string)
	}
	summary := strings.TrimSpace(cmdStr)
	if summary == "" {
		summary = strings.TrimSpace(pathStr)
	}
	if summary == "" {
		summary = strings.TrimSpace(patternStr)
	}
	if summary == "" {
		summary = name
	}
	capped, trunc := harness.CapOutput(output, harness.DefaultOutputCap)
	return &harness.ToolInfo{
		ToolCallID: id,
		Name:       displayName,
		Category:   cat,
		Title:      name,
		Summary:    summary,
		Command:    cmdStr,
		FilePath:   pathStr,
		Output:     capped,
		Truncated:  trunc,
		Status:     status,
	}
}

// Pi returns a unified patch for edits and the written content in the input for writes.
func piAddedLines(tool string, args map[string]any, result any) *int {
	count := 0
	switch strings.ToLower(tool) {
	case "write":
		content, ok := args["content"].(string)
		if !ok {
			return nil
		}
		count = strings.Count(content, "\n")
		if content != "" && !strings.HasSuffix(content, "\n") {
			count++
		}
	case "edit":
		obj, _ := result.(map[string]any)
		details, _ := obj["details"].(map[string]any)
		patch, ok := details["patch"].(string)
		if !ok {
			return nil
		}
		inHunk := false
		for line := range strings.SplitSeq(patch, "\n") {
			if strings.HasPrefix(line, "@@") {
				inHunk = true
			}
			if inHunk && strings.HasPrefix(line, "+") {
				count++
			}
		}
	default:
		return nil
	}
	return &count
}

func extractPiToolOutput(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case map[string]any:
		if content, ok := val["content"].([]any); ok {
			var sb strings.Builder
			for _, part := range content {
				if m, ok := part.(map[string]any); ok {
					if txt, ok := m["text"].(string); ok {
						if sb.Len() > 0 {
							sb.WriteByte('\n')
						}
						sb.WriteString(txt)
					}
				}
			}
			if sb.Len() > 0 {
				return sb.String()
			}
		}
		b, _ := json.Marshal(val)
		return string(b)
	default:
		b, _ := json.Marshal(val)
		return string(b)
	}
}

// piRPC implements Pi's newline-delimited JSON RPC framing on stdin/stdout with
// context-bounded writes and non-dropping, cancellable event delivery.
type piRPC struct {
	w          io.WriteCloser
	closeWOnce sync.Once
	writeCh    chan piWriteReq
	done       chan struct{}
	nextID     atomic.Int64
	mu         sync.Mutex
	pending    map[string]chan piRPCResult
	events     chan json.RawMessage
	readErr    error
	closed     bool
}

type piWriteReq struct {
	data []byte
	res  chan error
}

type piRPCResult struct {
	data json.RawMessage
	err  error
}

func newPiRPC(w io.WriteCloser, r io.Reader) *piRPC {
	c := &piRPC{
		w:       w,
		writeCh: make(chan piWriteReq, 32),
		done:    make(chan struct{}),
		pending: make(map[string]chan piRPCResult),
		events:  make(chan json.RawMessage, 256),
	}
	go c.writeLoop()
	go c.readLoop(r)
	return c
}

func (c *piRPC) Events() <-chan json.RawMessage { return c.events }

func (c *piRPC) ReadError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readErr
}

func (c *piRPC) writeLoop() {
	for {
		select {
		case req := <-c.writeCh:
			_, err := c.w.Write(req.data)
			req.res <- err
		case <-c.done:
			return
		}
	}
}

func (c *piRPC) Send(ctx context.Context, payload map[string]any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	req := piWriteReq{data: b, res: make(chan error, 1)}
	select {
	case c.writeCh <- req:
	case <-c.done:
		return io.EOF
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-req.res:
		return err
	case <-c.done:
		return io.EOF
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *piRPC) Call(ctx context.Context, payload map[string]any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	id := fmt.Sprintf("shoal-%d", c.nextID.Add(1))
	payload["id"] = id
	ch := make(chan piRPCResult, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, io.EOF
	}
	c.pending[id] = ch
	c.mu.Unlock()

	if err := c.Send(ctx, payload); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}
	select {
	case res := <-ch:
		return res.data, res.err
	case <-c.done:
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, io.EOF
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (c *piRPC) closeStdin() error {
	var err error
	c.closeWOnce.Do(func() {
		err = c.w.Close()
	})
	return err
}

func (c *piRPC) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return c.closeStdin()
	}
	c.closed = true
	close(c.done)
	pending := c.pending
	c.pending = make(map[string]chan piRPCResult)
	c.mu.Unlock()
	for _, ch := range pending {
		ch <- piRPCResult{err: io.EOF}
	}
	return c.closeStdin()
}

func (c *piRPC) readLoop(r io.Reader) {
	defer close(c.events)
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := readBoundedJSONLine(br, maxRPCLineBytes)
		if err != nil {
			if err != io.EOF {
				c.mu.Lock()
				if c.readErr == nil {
					c.readErr = err
				}
				c.mu.Unlock()
			}
			c.failAll(err)
			return
		}
		trimmed := strings.TrimSpace(string(line))
		if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
			continue
		}
		var env struct {
			ID      string          `json:"id"`
			Type    string          `json:"type"`
			Success bool            `json:"success"`
			Data    json.RawMessage `json:"data"`
			Error   string          `json:"error"`
		}
		if json.Unmarshal([]byte(trimmed), &env) != nil {
			continue
		}
		if env.Type == "response" && env.ID != "" {
			c.mu.Lock()
			ch, ok := c.pending[env.ID]
			delete(c.pending, env.ID)
			c.mu.Unlock()
			if ok {
				if !env.Success {
					msg := env.Error
					if msg == "" {
						msg = "pi rpc command failed"
					}
					ch <- piRPCResult{err: fmt.Errorf("%s", msg)}
				} else {
					ch <- piRPCResult{data: env.Data}
				}
			}
			continue
		}
		// Never silently drop session events (approvals, messages, agent_end): block cleanly until
		// consumed or until the RPC session closes.
		select {
		case c.events <- json.RawMessage(trimmed):
		case <-c.done:
			return
		}
	}
}

func (c *piRPC) failAll(err error) {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.done)
	}
	pending := c.pending
	c.pending = make(map[string]chan piRPCResult)
	c.mu.Unlock()
	for _, ch := range pending {
		ch <- piRPCResult{err: err}
	}
	_ = c.closeStdin()
}

func readBoundedJSONLine(br *bufio.Reader, maxBytes int) ([]byte, error) {
	var out []byte
	for {
		frag, isPrefix, err := br.ReadLine()
		if err != nil {
			return nil, err
		}
		if len(out)+len(frag) > maxBytes {
			return nil, fmt.Errorf("pi rpc frame exceeded %d byte limit", maxBytes)
		}
		out = append(out, frag...)
		if !isPrefix {
			return out, nil
		}
	}
}

func (s *session) Commands(ctx context.Context, _ string) ([]protocol.Completion, error) {
	return readPiCommands(ctx, s.rpc)
}

// A draft or a reopened session has no live RPC process. Query the same Pi
// installation in the target directory with per-(bin, root) TTL caching and singleflight
// deduplication so concurrent completions across projects never serialize or leak daemon CWD.
func (a *Adapter) Commands(ctx context.Context, root string) ([]protocol.Completion, error) {
	bin := a.resolveBin()
	if bin == "" {
		return nil, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	a.mu.RLock()
	customArgs := append([]string(nil), a.cfg.Args...)
	a.mu.RUnlock()

	key := piCommandCacheKey{bin: bin, root: strings.TrimSpace(root)}
	a.commandMu.Lock()
	if entry, ok := a.commandCache[key]; ok && time.Since(entry.fetchedAt) < time.Minute {
		out := append([]protocol.Completion(nil), entry.commands...)
		a.commandMu.Unlock()
		return out, nil
	}
	if inflight, ok := a.commandInflight[key]; ok {
		a.commandMu.Unlock()
		select {
		case <-inflight.done:
			return append([]protocol.Completion(nil), inflight.commands...), inflight.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &piCommandCall{done: make(chan struct{})}
	if a.commandInflight == nil {
		a.commandInflight = make(map[piCommandCacheKey]*piCommandCall)
	}
	a.commandInflight[key] = call
	a.commandMu.Unlock()

	// Run probe outside commandMu so slow RPC/shutdown never blocks other projects or cache hits.
	probeCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	var commands []protocol.Completion
	err := probePi(bin, key.root, customArgs, nil, func(rpc *piRPC) error {
		var rerr error
		commands, rerr = readPiCommands(probeCtx, rpc)
		return rerr
	})
	cancel()

	a.commandMu.Lock()
	delete(a.commandInflight, key)
	if err == nil {
		if a.commandCache == nil {
			a.commandCache = make(map[piCommandCacheKey]piCommandCacheEntry)
		}
		const maxCommandCacheEntries = 8
		if len(a.commandCache) >= maxCommandCacheEntries {
			var oldestKey piCommandCacheKey
			var oldestTime time.Time
			first := true
			for k, v := range a.commandCache {
				if first || v.fetchedAt.Before(oldestTime) {
					oldestKey, oldestTime, first = k, v.fetchedAt, false
				}
			}
			delete(a.commandCache, oldestKey)
		}
		a.commandCache[key] = piCommandCacheEntry{fetchedAt: time.Now(), commands: commands}
	}
	call.commands = commands
	call.err = err
	close(call.done)
	a.commandMu.Unlock()

	if err != nil {
		return nil, err
	}
	return append([]protocol.Completion(nil), commands...), nil
}

func readPiCommands(ctx context.Context, rpc *piRPC) ([]protocol.Completion, error) {
	raw, err := rpc.Call(ctx, map[string]any{"type": "get_commands"})
	if err != nil {
		return nil, err
	}
	var result struct {
		Commands []struct{ Name, Description, Source string }
	}
	if err = json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	var out []protocol.Completion
	for _, c := range result.Commands {
		out = append(out, protocol.Completion{Value: strings.TrimPrefix(c.Name, "skill:"), Detail: c.Description, Skill: c.Source == "skill"})
	}
	return out, nil
}

// Pi assigns the entry ID asynchronously. Match only a unique prompt on the
// active branch and reject positions on the far side of a compaction.
func (c *piRPC) forkBefore(ctx context.Context, digest string) error {
	unavailable := fmt.Errorf("pi rewind position unavailable")
	raw, err := c.Call(ctx, map[string]any{"type": "get_fork_messages"})
	if err != nil {
		return unavailable
	}
	var list struct {
		Messages []struct {
			EntryID string `json:"entryId"`
			Text    string `json:"text"`
		} `json:"messages"`
	}
	if json.Unmarshal(raw, &list) != nil {
		return unavailable
	}
	var target string
	for i, m := range list.Messages {
		if fmt.Sprintf("%x", sha256.Sum256([]byte(m.Text))) == digest {
			if i == 0 || target != "" {
				return unavailable
			}
			target = m.EntryID
		}
	}
	if target == "" {
		return unavailable
	}
	raw, err = c.Call(ctx, map[string]any{"type": "get_entries"})
	var tree struct {
		Leaf    string `json:"leafId"`
		Entries []struct {
			ID     string `json:"id"`
			Parent string `json:"parentId"`
			Kind   string `json:"type"`
		} `json:"entries"`
	}
	if err != nil || json.Unmarshal(raw, &tree) != nil {
		return unavailable
	}
	cursor := tree.Leaf
	for _, entry := range slices.Backward(tree.Entries) {
		if cursor == target {
			break
		}
		if entry.ID == cursor {
			if entry.Kind == "compaction" {
				return unavailable
			}
			cursor = entry.Parent
		}
	}
	if cursor != target {
		return unavailable
	}
	raw, err = c.Call(ctx, map[string]any{"type": "fork", "entryId": target})
	var response struct {
		Cancelled *bool `json:"cancelled"`
	}
	if err != nil || json.Unmarshal(raw, &response) != nil || response.Cancelled == nil || *response.Cancelled {
		return unavailable
	}
	return nil
}
