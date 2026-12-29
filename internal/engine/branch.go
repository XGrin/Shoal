package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

// smallFileLimit is how much of a HEAD file, or of a .git file, is read: either is a
// line long.
const smallFileLimit = 4096

// branchEntry is what a HEAD file said when it was last read, and the branch that
// names.
type branchEntry struct {
	head   string
	branch string
}

// branches remembers what each HEAD file said. A listing rereads that small file and
// asks Git only when it changed: a checkout switched anywhere shows at the next
// listing, and nothing runs while nothing changed.
type branches struct {
	mu      sync.Mutex
	entries map[string]branchEntry
}

func (b *branches) get(head string) (branchEntry, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.entries[head]
	return e, ok
}

func (b *branches) put(head string, e branchEntry) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.entries == nil {
		b.entries = make(map[string]branchEntry)
	}
	b.entries[head] = e
}

// withBranch is fillBranches for a single session, and withWorkspaceBranch for a
// project, whose branch is that of its root.
func (e *Engine) withBranch(sess protocol.Session) protocol.Session {
	one := []protocol.Session{sess}
	e.fillBranches(one)
	return one[0]
}

func (e *Engine) withWorkspaceBranch(ws protocol.Workspace) protocol.Workspace {
	ws.Branch = e.withBranch(protocol.Session{CWD: ws.RootPath}).Branch
	ws.DefaultWorktreeMode = e.loadWorkspaceWorktreeSettings(ws.ID).DefaultWorkspace
	return ws
}

// withEventBranch completes an event whose payload is a session, as a metadata change
// publishes one, with the branch of the session as it is now. A client replaces its
// copy of a session with what such an event carries, and events replayed to a client
// reconnecting carry what they carried when written.
func (e *Engine) withEventBranch(ev protocol.SessionEvent) protocol.SessionEvent {
	if ev.Kind != protocol.EventSessionUpdated || ev.ItemID != "" {
		return ev
	}
	var sess protocol.Session
	if json.Unmarshal(ev.Payload, &sess) != nil || sess.ID == "" {
		return ev
	}
	payload, err := json.Marshal(e.withBranch(sess))
	if err != nil {
		return ev
	}
	ev.Payload = payload
	return ev
}

// fillBranches sets the branch of each session from its checkout: the branch name,
// the short hash of a detached HEAD, or nothing outside a repository. Sessions of one
// directory, and of one repository, are each looked at once.
func (e *Engine) fillBranches(sessions []protocol.Session) {
	// A session without a directory of its own is checked out in its project's root,
	// for as long as the project exists.
	roots := map[string]string{}
	heads := map[string]string{}
	read := map[string]string{}
	for i := range sessions {
		sessions[i].WorktreeSetup = e.sessionWorktreeSetup(sessions[i].ID)
		sessions[i].ModelRetry = e.sessionModelRetry(sessions[i].ID)
		sessions[i].Compacting = e.sessionCompacting(sessions[i].ID)
		dir := sessions[i].CWD
		if dir == "" {
			root, known := roots[sessions[i].WorkspaceID]
			if !known {
				if ws, err := e.store.GetWorkspace(sessions[i].WorkspaceID); err == nil {
					root = ws.RootPath
				}
				roots[sessions[i].WorkspaceID] = root
			}
			dir = root
		}
		if dir == "" {
			sessions[i].Branch = ""
			continue
		}
		head, known := heads[dir]
		if !known {
			head, _ = headFileOf(dir)
			heads[dir] = head
		}
		if head == "" {
			sessions[i].Branch = ""
			continue
		}
		branch, known := read[head]
		if !known {
			branch = e.readHEAD(dir, head)
			read[head] = branch
		}
		sessions[i].Branch = branch
	}
}

// readHEAD names what the HEAD file says, as far as it can without Git.
func (e *Engine) readHEAD(dir, head string) string {
	text, ok := readSmallFile(head)
	if !ok {
		return ""
	}
	if cached, ok := e.branches.get(head); ok && cached.head == text {
		return cached.branch
	}
	branch := branchOfHEAD(text)
	if branch == "" {
		// A detached HEAD names a commit; how short to write its hash is Git's call.
		// Only an answer is kept: a Git that failed to answer is asked again.
		short, ok := e.shortHead(dir)
		if !ok {
			return ""
		}
		branch = short
	}
	e.branches.put(head, branchEntry{head: text, branch: branch})
	return branch
}

// headFileOf is the path of the HEAD file of the repository dir is in, by the layout
// Git documents: a .git directory, or, for a linked worktree, a .git file naming the
// directory Git keeps for it. A directory below the checkout belongs to the same
// repository.
func headFileOf(dir string) (string, bool) {
	for d := dir; ; {
		dotGit := filepath.Join(d, ".git")
		if info, err := os.Stat(dotGit); err == nil {
			if info.IsDir() {
				return filepath.Join(dotGit, "HEAD"), true
			}
			if !info.Mode().IsRegular() {
				return "", false
			}
			data, ok := readSmallFile(dotGit)
			if !ok {
				return "", false
			}
			gitDir, ok := strings.CutPrefix(strings.TrimSpace(data), "gitdir:")
			if !ok {
				return "", false
			}
			gitDir = filepath.Clean(strings.TrimSpace(gitDir))
			if !filepath.IsAbs(gitDir) {
				gitDir = filepath.Join(d, gitDir)
			}
			return filepath.Join(gitDir, "HEAD"), true
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", false
		}
		d = parent
	}
}

// branchOfHEAD is the branch a HEAD file names; a detached HEAD names none.
func branchOfHEAD(head string) string {
	ref, ok := strings.CutPrefix(head, "ref: ")
	if !ok {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(ref), "refs/heads/")
}

// readSmallFile is the content of a short regular file. Anything else, a pipe, a
// device, a file too long or missing, reads as absent rather than holding the caller
// or filling memory: what a checkout holds is not the Engine's to trust.
func readSmallFile(name string) (string, bool) {
	info, err := os.Stat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > smallFileLimit {
		return "", false
	}
	data, err := os.ReadFile(name)
	if err != nil {
		return "", false
	}
	return string(data), true
}

// shortHead is what Git prints for the commit a detached HEAD names, without hooks or
// a configured fsmonitor, as the other Git calls of the Engine run.
func (e *Engine) shortHead(dir string) (string, bool) {
	ctx, cancel := context.WithTimeout(e.baseCtx, 5*time.Second)
	defer cancel()
	cmd, err := e.safeGitCmd(ctx, "-C", dir, "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", false
	}
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}
