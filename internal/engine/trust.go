package engine

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

// piTrustResources are the project-local entries Pi loads only for a trusted
// folder, as Pi's own hasTrustRequiringProjectResources lists them.
var piTrustResources = []string{"settings.json", "mcp.json", "extensions", "skills", "prompts", "themes", "SYSTEM.md", "APPEND_SYSTEM.md"}

// piTrustResourcesIn lists what Pi would hold back for a conversation running
// in cwd: a `.pi` entry there, or an `.agents/skills` folder in it or an
// ancestor other than the user's own. Empty means Pi loads everything unasked.
func piTrustResourcesIn(cwd string) []string {
	if cwd == "" {
		return nil
	}
	var found []string
	for _, entry := range piTrustResources {
		if _, err := os.Stat(filepath.Join(cwd, ".pi", entry)); err == nil {
			found = append(found, ".pi/"+entry)
		}
	}
	home, _ := os.UserHomeDir()
	userSkills := filepath.Join(canonicalDir(home), ".agents", "skills")
	for dir := canonicalDir(cwd); ; {
		if skills := filepath.Join(dir, ".agents", "skills"); skills != userSkills {
			if _, err := os.Stat(skills); err == nil {
				found = append(found, ".agents/skills")
				break
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return found
}

func canonicalDir(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

// sessionProjectTrust is the decision handed to Pi for a conversation. Shoal
// always decides for Pi, a conversation outside any project included: left
// undecided, Pi consults its own trust records, which asking replaces. Other
// agents load their own configuration.
func (e *Engine) sessionProjectTrust(sess protocol.Session) (protocol.ProjectTrust, error) {
	if sess.Provider != protocol.ProviderPi {
		return protocol.ProjectTrustUndecided, nil
	}
	ws, err := e.store.GetWorkspace(sess.WorkspaceID)
	if errors.Is(err, storage.ErrNotFound) {
		return protocol.ProjectTrustDeclined, nil
	}
	if err != nil {
		return protocol.ProjectTrustUndecided, err
	}
	return ws.PiTrust, nil
}

// ProjectTrustCheck reports whether a Pi conversation about to start still
// needs a trust decision: its project holds Pi resources and has none, and it
// lists them. The conversation is an existing one, or a new one in a
// workspace, at its root or in the given worktree. A project without Pi
// resources needs no decision.
func (e *Engine) ProjectTrustCheck(params protocol.ProjectTrustCheckParams) (protocol.ProjectTrustStatus, error) {
	provider, workspaceID, cwd := params.Provider, params.WorkspaceID, params.WorktreePath
	if params.SessionID != "" {
		sess, err := e.store.GetSession(params.SessionID)
		if err != nil {
			return protocol.ProjectTrustStatus{}, err
		}
		if provider == "" {
			provider = sess.Provider
		}
		workspaceID, cwd = sess.WorkspaceID, sess.CWD
	}
	if provider != protocol.ProviderPi || workspaceID == "" {
		return protocol.ProjectTrustStatus{}, nil
	}
	ws, err := e.store.GetWorkspace(workspaceID)
	if errors.Is(err, storage.ErrNotFound) {
		return protocol.ProjectTrustStatus{}, nil
	}
	if err != nil {
		return protocol.ProjectTrustStatus{}, err
	}
	if ws.PiTrust != protocol.ProjectTrustUndecided {
		return protocol.ProjectTrustStatus{}, nil
	}
	if cwd == "" {
		cwd = ws.RootPath
	}
	found := piTrustResourcesIn(cwd)
	if len(found) == 0 {
		return protocol.ProjectTrustStatus{}, nil
	}
	return protocol.ProjectTrustStatus{Required: true, Workspace: ws, Resources: found}, nil
}
