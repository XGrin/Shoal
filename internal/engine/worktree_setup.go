package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/platform"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

const (
	workspaceWorktreeMetaPrefix      = "workspace_worktree_settings:"
	worktreeIncludeFileName          = ".worktreeinclude"
	maxWorktreeIncludeBytes          = 256 * 1024
	defaultWorktreeCopyTimeout       = 2 * time.Minute
	defaultWorktreeCopyMaxDepth      = 64
	defaultWorktreeCopyMaxEntries    = 10_000
	defaultWorktreeCopyMaxBytes      = 512 * 1024 * 1024
	defaultWorktreeSetupCmdTimeout   = 10 * time.Minute
	worktreeSetupOutputFlushInterval = 120 * time.Millisecond
)

type worktreeSetupEntry struct {
	state       protocol.WorktreeSetup
	workspaceID string
	repoRoot    string
	worktreeDir string
	waitCh      chan struct{}
	waitClosed  bool
	cancel      context.CancelFunc
	runGen      uint64
}

func (ent *worktreeSetupEntry) closeWaitLocked() {
	if ent != nil && !ent.waitClosed && ent.waitCh != nil {
		ent.waitClosed = true
		close(ent.waitCh)
	}
}

func workspaceWorktreeMetaKey(workspaceID string) string {
	return workspaceWorktreeMetaPrefix + workspaceID
}

func (e *Engine) loadWorkspaceWorktreeSettings(workspaceID string) protocol.WorkspaceWorktreeSettings {
	if strings.TrimSpace(workspaceID) == "" {
		return protocol.DefaultWorkspaceWorktreeSettings()
	}
	raw, err := e.store.GetHostMeta(workspaceWorktreeMetaKey(workspaceID))
	if err != nil || strings.TrimSpace(raw) == "" {
		return protocol.DefaultWorkspaceWorktreeSettings()
	}
	cfg := protocol.DefaultWorkspaceWorktreeSettings()
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return protocol.DefaultWorkspaceWorktreeSettings()
	}
	return cfg.Normalize()
}

// WorkspaceWorktreeSettings returns a workspace's persisted per-project worktree
// configuration along with any entries detected in its .worktreeinclude file.
func (e *Engine) WorkspaceWorktreeSettings(workspaceID string) (protocol.WorkspaceWorktreeSettingsResult, error) {
	ws, err := e.store.GetWorkspace(workspaceID)
	if err != nil {
		return protocol.WorkspaceWorktreeSettingsResult{}, err
	}
	cfg := e.loadWorkspaceWorktreeSettings(ws.ID)
	present, patterns, _ := readWorktreeIncludeFile(ws.RootPath)
	return protocol.WorkspaceWorktreeSettingsResult{
		WorkspaceID:        ws.ID,
		Settings:           cfg,
		IncludeFilePresent: present,
		IncludePatterns:    patterns,
	}, nil
}

// SetWorkspaceWorktreeSettings validates and persists per-project worktree settings
// for workspaceID, broadcasting an updated workspace summary to connected clients.
func (e *Engine) SetWorkspaceWorktreeSettings(params protocol.WorkspaceWorktreeSettingsSetParams) (protocol.WorkspaceWorktreeSettingsResult, error) {
	ws, err := e.store.GetWorkspace(params.WorkspaceID)
	if err != nil {
		return protocol.WorkspaceWorktreeSettingsResult{}, err
	}
	if !params.Settings.DefaultWorkspace.Valid() {
		return protocol.WorkspaceWorktreeSettingsResult{}, fmt.Errorf("%w: invalid default_workspace %q", storage.ErrInvalidInput, params.Settings.DefaultWorkspace)
	}
	cfg := params.Settings.Normalize()
	for _, pat := range cfg.CopyFiles {
		if err := protocol.ValidateCopyPattern(pat); err != nil {
			return protocol.WorkspaceWorktreeSettingsResult{}, fmt.Errorf("%w: %v", storage.ErrInvalidInput, err)
		}
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return protocol.WorkspaceWorktreeSettingsResult{}, err
	}
	if err := e.store.SetHostMeta(workspaceWorktreeMetaKey(ws.ID), string(data)); err != nil {
		return protocol.WorkspaceWorktreeSettingsResult{}, err
	}
	ws = e.withWorkspaceBranch(ws)
	e.publishWorkspaceUpdated(ws)

	present, patterns, _ := readWorktreeIncludeFile(ws.RootPath)
	return protocol.WorkspaceWorktreeSettingsResult{
		WorkspaceID:        ws.ID,
		Settings:           cfg,
		IncludeFilePresent: present,
		IncludePatterns:    patterns,
	}, nil
}

func readWorktreeIncludeFile(repoRoot string) (bool, []string, error) {
	if strings.TrimSpace(repoRoot) == "" {
		return false, nil, nil
	}
	incPath := filepath.Join(repoRoot, worktreeIncludeFileName)
	info, err := os.Lstat(incPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil, nil
		}
		return false, nil, err
	}
	if info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		// Resolve symlinks only when they stay within the project root.
		if info.Mode()&os.ModeSymlink != 0 {
			canonRoot, err := filepath.EvalSymlinks(repoRoot)
			if err != nil {
				return false, nil, err
			}
			canonInc, err := filepath.EvalSymlinks(incPath)
			if err != nil {
				return false, nil, err
			}
			if !isWithinDir(canonRoot, canonInc) {
				return false, nil, fmt.Errorf(".worktreeinclude symlink escapes project root")
			}
		} else {
			return false, nil, nil
		}
	}
	f, err := os.Open(incPath)
	if err != nil {
		return false, nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxWorktreeIncludeBytes))
	if err != nil {
		return false, nil, err
	}
	return true, protocol.ParseWorktreeInclude(string(data)), nil
}

func mergeCopyPatterns(includePatterns, configPatterns []string) []string {
	if len(includePatterns) == 0 && len(configPatterns) == 0 {
		return nil
	}
	out := make([]string, 0, len(includePatterns)+len(configPatterns))
	seen := make(map[string]struct{}, len(includePatterns)+len(configPatterns))
	for _, list := range [][]string{includePatterns, configPatterns} {
		for _, raw := range list {
			p := strings.TrimSpace(raw)
			if p == "" {
				continue
			}
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	return out
}

func (e *Engine) sessionWorktreeSetup(sessionID string) *protocol.WorktreeSetup {
	if sessionID == "" {
		return nil
	}
	e.setupMu.Lock()
	defer e.setupMu.Unlock()
	ent := e.worktreeSetups[sessionID]
	if ent == nil {
		return nil
	}
	return ent.state.Clone()
}

func (e *Engine) publishWorktreeSetup(st *protocol.WorktreeSetup) {
	if st == nil || st.SessionID == "" {
		return
	}
	raw, err := json.Marshal(st)
	if err != nil {
		slog.Warn("marshal worktree setup event", "session_id", st.SessionID, "error", err)
		return
	}
	e.publishHost(protocol.SessionEvent{
		Kind:      protocol.EventWorktreeSetupUpdated,
		SessionID: st.SessionID,
		Payload:   raw,
		Timestamp: time.Now().UTC(),
	})
}

func (e *Engine) prepareWorktreeSetup(sess protocol.Session, baseRef string) (*protocol.WorktreeSetup, func()) {
	if sess.ParentSessionID != "" || sess.WorkspaceID == "" || sess.CWD == "" {
		return nil, nil
	}
	ws, err := e.store.GetWorkspace(sess.WorkspaceID)
	if err != nil {
		return nil, nil
	}
	cfg := e.loadWorkspaceWorktreeSettings(ws.ID)
	includePresent, includePatterns, includeErr := readWorktreeIncludeFile(ws.RootPath)
	merged := mergeCopyPatterns(includePatterns, cfg.CopyFiles)
	if !includePresent && includeErr == nil && len(merged) == 0 && len(cfg.SetupCommands) == 0 {
		return nil, nil
	}
	if len(merged) == 0 && includeErr == nil && len(cfg.SetupCommands) == 0 {
		return nil, nil
	}

	now := time.Now().UTC()
	ent := &worktreeSetupEntry{
		workspaceID: ws.ID,
		repoRoot:    ws.RootPath,
		worktreeDir: sess.CWD,
		waitCh:      make(chan struct{}),
		runGen:      1,
		state: protocol.WorktreeSetup{
			SessionID:    sess.ID,
			Revision:     1,
			Status:       protocol.WorktreeSetupRunning,
			Branch:       sess.Branch,
			BaseRef:      baseRef,
			WaitForSetup: cfg.WaitForSetup,
			Steps:        buildInitialSetupSteps(baseRef, includePresent, len(merged) > 0 || includeErr != nil, cfg.SetupCommands),
			StartedAt:    now,
		},
	}

	runCtx, cancel := context.WithCancel(e.baseCtx)
	ent.cancel = cancel

	e.setupMu.Lock()
	e.worktreeSetups[sess.ID] = ent
	snap := ent.state.Clone()
	e.setupMu.Unlock()

	start := func() {
		e.launchWorktreeSetup(runCtx, ent, 1, cfg, includePresent, includePatterns, includeErr)
	}
	return snap, start
}

func buildInitialSetupSteps(baseRef string, includePresent, hasCopy bool, commands []string) []protocol.WorktreeSetupStep {
	copyStatus := protocol.WorktreeStepSkipped
	if hasCopy {
		copyStatus = protocol.WorktreeStepPending
	}
	cmdStatus := protocol.WorktreeStepSkipped
	firstCmd := ""
	if len(commands) > 0 {
		cmdStatus = protocol.WorktreeStepPending
		firstCmd = commands[0]
	}
	return []protocol.WorktreeSetupStep{
		{
			Kind:   protocol.WorktreeStepCreate,
			Status: protocol.WorktreeStepDone,
			Detail: baseRef,
		},
		{
			Kind:           protocol.WorktreeStepCopy,
			Status:         copyStatus,
			HasIncludeFile: includePresent,
		},
		{
			Kind:    protocol.WorktreeStepCommand,
			Status:  cmdStatus,
			Command: firstCmd,
		},
	}
}

func (e *Engine) launchWorktreeSetup(runCtx context.Context, ent *worktreeSetupEntry, gen uint64, cfg protocol.WorkspaceWorktreeSettings, includePresent bool, includePatterns []string, includeErr error) {
	unpin := e.pinWorktreePath(ent.worktreeDir)
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer unpin()
		e.runWorktreeSetup(runCtx, ent, gen, cfg, includePresent, includePatterns, includeErr)
	}()
}

// RetryWorktreeSetup re-runs file copy and initialization commands for a session's
// worktree using the project's latest settings and .worktreeinclude file.
func (e *Engine) RetryWorktreeSetup(sessionID string) (protocol.WorktreeSetup, error) {
	if strings.TrimSpace(sessionID) == "" {
		return protocol.WorktreeSetup{}, fmt.Errorf("%w: session_id is required", storage.ErrInvalidInput)
	}
	sess, err := e.store.GetSession(sessionID)
	if err != nil {
		return protocol.WorktreeSetup{}, err
	}
	if sess.WorkspaceID == "" || sess.CWD == "" {
		return protocol.WorktreeSetup{}, fmt.Errorf("%w: session has no managed worktree", storage.ErrInvalidInput)
	}
	ws, err := e.store.GetWorkspace(sess.WorkspaceID)
	if err != nil {
		return protocol.WorktreeSetup{}, err
	}
	if canonicalPathKey(sess.CWD) == canonicalPathKey(ws.RootPath) {
		return protocol.WorktreeSetup{}, fmt.Errorf("%w: session uses the main project folder", storage.ErrInvalidInput)
	}
	sess = e.withBranch(sess)
	cfg := e.loadWorkspaceWorktreeSettings(ws.ID)
	includePresent, includePatterns, includeErr := readWorktreeIncludeFile(ws.RootPath)
	merged := mergeCopyPatterns(includePatterns, cfg.CopyFiles)

	e.setupMu.Lock()
	ent := e.worktreeSetups[sessionID]
	if ent != nil && ent.state.Status == protocol.WorktreeSetupRunning {
		snap := ent.state.Clone()
		e.setupMu.Unlock()
		return *snap, nil
	}
	now := time.Now().UTC()
	baseRef := ""
	rev := int64(1)
	var gen uint64 = 1
	if ent == nil {
		ent = &worktreeSetupEntry{
			workspaceID: ws.ID,
			repoRoot:    ws.RootPath,
			worktreeDir: sess.CWD,
			waitCh:      make(chan struct{}),
		}
		e.worktreeSetups[sessionID] = ent
	} else {
		baseRef = ent.state.BaseRef
		rev = ent.state.Revision + 1
		gen = ent.runGen + 1
		if ent.waitClosed {
			ent.waitCh = make(chan struct{})
			ent.waitClosed = false
		}
	}
	ent.workspaceID = ws.ID
	ent.repoRoot = ws.RootPath
	ent.worktreeDir = sess.CWD
	ent.runGen = gen

	if len(merged) == 0 && includeErr == nil && len(cfg.SetupCommands) == 0 {
		ent.state = protocol.WorktreeSetup{
			SessionID:    sessionID,
			Revision:     rev,
			Status:       protocol.WorktreeSetupDone,
			Branch:       sess.Branch,
			BaseRef:      baseRef,
			WaitForSetup: cfg.WaitForSetup,
			Steps:        buildInitialSetupSteps(baseRef, includePresent, false, nil),
			StartedAt:    now,
			FinishedAt:   &now,
		}
		ent.closeWaitLocked()
		snap := ent.state.Clone()
		e.setupMu.Unlock()
		e.publishWorktreeSetup(snap)
		return *snap, nil
	}

	runCtx, cancel := context.WithCancel(e.baseCtx)
	ent.cancel = cancel
	ent.state = protocol.WorktreeSetup{
		SessionID:    sessionID,
		Revision:     rev,
		Status:       protocol.WorktreeSetupRunning,
		Branch:       sess.Branch,
		BaseRef:      baseRef,
		WaitForSetup: cfg.WaitForSetup,
		Steps:        buildInitialSetupSteps(baseRef, includePresent, len(merged) > 0 || includeErr != nil, cfg.SetupCommands),
		StartedAt:    now,
	}
	snap := ent.state.Clone()
	e.setupMu.Unlock()

	e.publishWorktreeSetup(snap)
	e.launchWorktreeSetup(runCtx, ent, gen, cfg, includePresent, includePatterns, includeErr)
	return *snap, nil
}

// SkipWorktreeSetup cancels any in-flight preparation steps for sessionID,
// marks setup as skipped, and releases any first turn waiting on it.
func (e *Engine) SkipWorktreeSetup(sessionID string) (protocol.WorktreeSetup, error) {
	if strings.TrimSpace(sessionID) == "" {
		return protocol.WorktreeSetup{}, fmt.Errorf("%w: session_id is required", storage.ErrInvalidInput)
	}
	e.setupMu.Lock()
	ent := e.worktreeSetups[sessionID]
	if ent == nil {
		e.setupMu.Unlock()
		return protocol.WorktreeSetup{}, storage.ErrNotFound
	}
	if ent.state.Status == protocol.WorktreeSetupDone || ent.state.Status == protocol.WorktreeSetupSkipped {
		snap := ent.state.Clone()
		e.setupMu.Unlock()
		return *snap, nil
	}
	cancel := ent.cancel
	ent.cancel = nil
	ent.runGen++
	now := time.Now().UTC()
	ent.state.Revision++
	ent.state.Status = protocol.WorktreeSetupSkipped
	ent.state.Error = ""
	ent.state.ExitCode = nil
	ent.state.FinishedAt = &now
	for i := range ent.state.Steps {
		if ent.state.Steps[i].Status != protocol.WorktreeStepDone {
			ent.state.Steps[i].Status = protocol.WorktreeStepSkipped
		}
	}
	ent.closeWaitLocked()
	snap := ent.state.Clone()
	e.setupMu.Unlock()

	if cancel != nil {
		cancel()
	}
	e.publishWorktreeSetup(snap)
	return *snap, nil
}

func (e *Engine) cancelWorktreeSetup(sessionID string) {
	e.setupMu.Lock()
	ent := e.worktreeSetups[sessionID]
	if ent == nil {
		e.setupMu.Unlock()
		return
	}
	cancel := ent.cancel
	ent.cancel = nil
	ent.runGen++
	ent.closeWaitLocked()
	delete(e.worktreeSetups, sessionID)
	e.setupMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (e *Engine) cancelAllWorktreeSetups() {
	e.setupMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(e.worktreeSetups))
	for id, ent := range e.worktreeSetups {
		if ent.cancel != nil {
			cancels = append(cancels, ent.cancel)
			ent.cancel = nil
		}
		ent.runGen++
		ent.closeWaitLocked()
		delete(e.worktreeSetups, id)
	}
	e.setupMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// waitForWorktreeSetup blocks a turn until the session's initial worktree
// preparation finishes or is skipped, when WaitForSetup is enabled.
func (e *Engine) waitForWorktreeSetup(sessionID, turnID string) error {
	e.setupMu.Lock()
	ent := e.worktreeSetups[sessionID]
	if ent == nil || !ent.state.WaitForSetup || ent.state.Status == protocol.WorktreeSetupDone || ent.state.Status == protocol.WorktreeSetupSkipped {
		e.setupMu.Unlock()
		return nil
	}
	waitCh := ent.waitCh
	e.setupMu.Unlock()

	waitCtx, cancelWait := context.WithCancel(e.baseCtx)
	defer cancelWait()

	e.liveMu.Lock()
	cancelled := e.cancelPending[turnID]
	if !cancelled {
		e.turnCancels[turnID] = cancelWait
	}
	e.liveMu.Unlock()
	if cancelled {
		return context.Canceled
	}
	defer func() {
		e.liveMu.Lock()
		delete(e.turnCancels, turnID)
		e.liveMu.Unlock()
	}()

	select {
	case <-waitCh:
		if e.baseCtx.Err() != nil {
			return e.baseCtx.Err()
		}
		return nil
	case <-waitCtx.Done():
		return waitCtx.Err()
	}
}

func (e *Engine) runWorktreeSetup(runCtx context.Context, ent *worktreeSetupEntry, gen uint64, cfg protocol.WorkspaceWorktreeSettings, includePresent bool, includePatterns []string, includeErr error) {
	update := func(mutate func(*protocol.WorktreeSetup)) (*protocol.WorktreeSetup, bool) {
		e.setupMu.Lock()
		defer e.setupMu.Unlock()
		if ent.runGen != gen {
			return nil, false
		}
		mutate(&ent.state)
		ent.state.Revision++
		if ent.state.Status == protocol.WorktreeSetupDone || ent.state.Status == protocol.WorktreeSetupSkipped {
			ent.closeWaitLocked()
		}
		return ent.state.Clone(), true
	}

	fail := func(stepIdx int, errMsg string, exitCode *int) {
		now := time.Now().UTC()
		snap, ok := update(func(st *protocol.WorktreeSetup) {
			st.Status = protocol.WorktreeSetupFailed
			st.Error = errMsg
			st.ExitCode = exitCode
			st.FinishedAt = &now
			if stepIdx >= 0 && stepIdx < len(st.Steps) {
				st.Steps[stepIdx].Status = protocol.WorktreeStepFailed
				st.Steps[stepIdx].Detail = errMsg
				st.Steps[stepIdx].ExitCode = exitCode
			}
		})
		if ok {
			e.publishWorktreeSetup(snap)
		}
	}

	// Step 2: Copy files from .worktreeinclude and project copy_files.
	merged := mergeCopyPatterns(includePatterns, cfg.CopyFiles)
	if includeErr != nil {
		fail(1, includeErr.Error(), nil)
		return
	}
	if len(merged) > 0 {
		if snap, ok := update(func(st *protocol.WorktreeSetup) {
			st.Steps[1].Status = protocol.WorktreeStepRunning
			st.Steps[1].HasIncludeFile = includePresent
		}); ok {
			e.publishWorktreeSetup(snap)
		} else {
			return
		}
		copyCtx, cancelCopy := context.WithTimeout(runCtx, defaultWorktreeCopyTimeout)
		copied, err := copyWorktreeFiles(copyCtx, ent.repoRoot, ent.worktreeDir, merged)
		cancelCopy()
		if err != nil {
			if runCtx.Err() != nil {
				return
			}
			errMsg := err.Error()
			if errors.Is(copyCtx.Err(), context.DeadlineExceeded) {
				errMsg = fmt.Sprintf("file copy timed out after %s", defaultWorktreeCopyTimeout)
			}
			fail(1, errMsg, nil)
			return
		}
		if snap, ok := update(func(st *protocol.WorktreeSetup) {
			st.Steps[1].Status = protocol.WorktreeStepDone
			st.Steps[1].CopiedFiles = copied
		}); ok {
			e.publishWorktreeSetup(snap)
		} else {
			return
		}
	}

	// Step 3: Run initialization commands sequentially in the worktree directory.
	if len(cfg.SetupCommands) > 0 {
		outBuf := newSetupOutputBuffer(protocol.MaxWorktreeSetupOutputBytes, func(text string, truncated bool) {
			if snap, ok := update(func(st *protocol.WorktreeSetup) {
				st.Output = text
				st.OutputTruncated = truncated
			}); ok {
				e.publishWorktreeSetup(snap)
			}
		})
		for _, cmdStr := range cfg.SetupCommands {
			if runCtx.Err() != nil {
				return
			}
			if snap, ok := update(func(st *protocol.WorktreeSetup) {
				st.Steps[2].Status = protocol.WorktreeStepRunning
				st.Steps[2].Command = cmdStr
			}); ok {
				e.publishWorktreeSetup(snap)
			} else {
				return
			}

			cmdCtx, cancelCmd := context.WithTimeout(runCtx, defaultWorktreeSetupCmdTimeout)
			exitCode, err := runSetupCommand(cmdCtx, ent.worktreeDir, cmdStr, outBuf)
			cancelCmd()
			outBuf.FlushNow()

			if runCtx.Err() != nil {
				return
			}
			if err != nil {
				code := exitCode
				var codePtr *int
				if code != 0 {
					codePtr = &code
				}
				errMsg := err.Error()
				if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
					errMsg = fmt.Sprintf("command timed out after %s", defaultWorktreeSetupCmdTimeout)
				}
				fail(2, errMsg, codePtr)
				return
			}
		}
		if snap, ok := update(func(st *protocol.WorktreeSetup) {
			st.Steps[2].Status = protocol.WorktreeStepDone
		}); ok {
			e.publishWorktreeSetup(snap)
		} else {
			return
		}
	}

	now := time.Now().UTC()
	if snap, ok := update(func(st *protocol.WorktreeSetup) {
		st.Status = protocol.WorktreeSetupDone
		st.FinishedAt = &now
	}); ok {
		e.publishWorktreeSetup(snap)
	}
}

type setupOutputBuffer struct {
	mu        sync.Mutex
	maxBytes  int
	buf       []byte
	truncated bool
	lastFlush time.Time
	dirty     bool
	onFlush   func(text string, truncated bool)
}

func newSetupOutputBuffer(maxBytes int, onFlush func(text string, truncated bool)) *setupOutputBuffer {
	if maxBytes <= 0 {
		maxBytes = protocol.MaxWorktreeSetupOutputBytes
	}
	return &setupOutputBuffer{
		maxBytes: maxBytes,
		onFlush:  onFlush,
	}
}

func (b *setupOutputBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	var flushText string
	var flushTrunc bool
	shouldFlush := false

	b.mu.Lock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.maxBytes {
		excess := len(b.buf) - b.maxBytes
		// Advance to the start of a valid UTF-8 rune and preferably a line boundary.
		cut := excess
		for cut < len(b.buf) && !utf8.RuneStart(b.buf[cut]) {
			cut++
		}
		b.buf = append([]byte(nil), b.buf[cut:]...)
		b.truncated = true
	}
	b.dirty = true
	if b.onFlush != nil && time.Since(b.lastFlush) >= worktreeSetupOutputFlushInterval {
		flushText = string(b.buf)
		flushTrunc = b.truncated
		b.lastFlush = time.Now()
		b.dirty = false
		shouldFlush = true
	}
	b.mu.Unlock()

	if shouldFlush {
		b.onFlush(flushText, flushTrunc)
	}
	return len(p), nil
}

func (b *setupOutputBuffer) FlushNow() {
	b.mu.Lock()
	if !b.dirty || b.onFlush == nil {
		b.mu.Unlock()
		return
	}
	text := string(b.buf)
	trunc := b.truncated
	b.lastFlush = time.Now()
	b.dirty = false
	b.mu.Unlock()

	b.onFlush(text, trunc)
}

func runSetupCommand(ctx context.Context, worktreeDir, cmdStr string, outBuf *setupOutputBuffer) (int, error) {
	_, _ = outBuf.Write([]byte("$ " + cmdStr + "\n"))
	outBuf.FlushNow()

	cmd := platform.ShellCommand(cmdStr)
	cmd.Dir = worktreeDir
	cmd.Env = setupCommandEnv()
	cmd.Stdout = outBuf
	cmd.Stderr = outBuf

	mp, err := platform.StartManagedProcess(cmd)
	if err != nil {
		return 1, err
	}

	stopDone := make(chan struct{})
	go func() {
		defer close(stopDone)
		select {
		case <-ctx.Done():
			_ = mp.Shutdown(2 * time.Second)
		case <-mp.Done():
		}
	}()

	waitErr := mp.Wait()
	<-stopDone
	if waitErr == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		return exitErr.ExitCode(), waitErr
	}
	return 1, waitErr
}

func setupCommandEnv() []string {
	env := platform.SanitizedEnv(nil, nil)
	if runtime.GOOS != "darwin" {
		return env
	}
	// GUI launches on macOS often omit Homebrew / usr-local paths from PATH.
	extras := []string{"/opt/homebrew/bin", "/usr/local/bin"}
	for i, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			cur := strings.TrimPrefix(kv, "PATH=")
			parts := filepath.SplitList(cur)
			for _, dir := range extras {
				if !slices.Contains(parts, dir) {
					if info, err := os.Stat(dir); err == nil && info.IsDir() {
						parts = append(parts, dir)
					}
				}
			}
			env[i] = "PATH=" + strings.Join(parts, string(os.PathListSeparator))
			return env
		}
	}
	return env
}

func isWithinDir(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

type worktreeCopyLimits struct {
	maxDepth   int
	maxEntries int
	maxBytes   int64
}

func defaultWorktreeCopyLimits() worktreeCopyLimits {
	return worktreeCopyLimits{
		maxDepth:   defaultWorktreeCopyMaxDepth,
		maxEntries: defaultWorktreeCopyMaxEntries,
		maxBytes:   defaultWorktreeCopyMaxBytes,
	}
}

type worktreeCopyState struct {
	limits      worktreeCopyLimits
	entries     int
	bytesCopied int64
	visitedDirs map[string]struct{}
}

func newWorktreeCopyState(limits worktreeCopyLimits) *worktreeCopyState {
	return &worktreeCopyState{
		limits:      limits,
		visitedDirs: make(map[string]struct{}),
	}
}

type worktreeCopyPathError struct {
	rel string
	err error
}

func (e *worktreeCopyPathError) Error() string {
	return fmt.Sprintf("%s: %v", e.rel, e.err)
}

func (e *worktreeCopyPathError) Unwrap() error {
	return e.err
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func hasSymlinkParent(canonRoot, target string) (bool, error) {
	rel, err := filepath.Rel(canonRoot, target)
	if err != nil {
		return false, err
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false, nil
	}
	parent := filepath.Dir(rel)
	if parent == "." || parent == "" {
		return false, nil
	}
	cur := canonRoot
	for _, part := range strings.Split(parent, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			return false, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return true, nil
		}
	}
	return false, nil
}

func copyWorktreeFiles(ctx context.Context, repoRoot, worktreeDir string, patterns []string) ([]string, error) {
	return copyWorktreeFilesWithLimits(ctx, repoRoot, worktreeDir, patterns, defaultWorktreeCopyLimits())
}

func copyWorktreeFilesWithLimits(ctx context.Context, repoRoot, worktreeDir string, patterns []string, limits worktreeCopyLimits) ([]string, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	canonRoot, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve project root: %w", err)
	}
	canonWT, err := filepath.EvalSymlinks(worktreeDir)
	if err != nil {
		return nil, fmt.Errorf("resolve worktree directory: %w", err)
	}

	var directPatterns []string
	var globPatterns []string
	for _, raw := range patterns {
		if err := protocol.ValidateCopyPattern(raw); err != nil {
			return nil, err
		}
		norm := strings.TrimSuffix(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"), "/")
		if norm == "" || norm == "." {
			continue
		}
		if strings.ContainsAny(norm, "*?[") {
			globPatterns = append(globPatterns, norm)
		} else {
			directPatterns = append(directPatterns, norm)
		}
	}

	matchedSet := make(map[string]struct{})
	for _, rel := range directPatterns {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		src := filepath.Join(canonRoot, filepath.FromSlash(rel))
		if _, err := os.Lstat(src); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("inspect %s: %w", rel, err)
		}
		matchedSet[rel] = struct{}{}
	}

	if len(globPatterns) > 0 {
		if err := collectWorktreeGlobMatches(ctx, canonRoot, globPatterns, matchedSet, nil); err != nil {
			return nil, err
		}
	}

	if len(matchedSet) == 0 {
		return nil, nil
	}
	matched := make([]string, 0, len(matchedSet))
	for rel := range matchedSet {
		matched = append(matched, rel)
	}
	slices.Sort(matched)

	state := newWorktreeCopyState(limits)
	copied := make([]string, 0, len(matched))
	for _, rel := range matched {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		src := filepath.Join(canonRoot, filepath.FromSlash(rel))
		dst := filepath.Join(canonWT, filepath.FromSlash(rel))
		if err := copyEntryChecked(ctx, canonRoot, canonWT, src, dst, 0, state); err != nil {
			return nil, fmt.Errorf("copy %s: %w", rel, err)
		}
		copied = append(copied, rel)
	}
	return copied, nil
}

func copyEntryChecked(ctx context.Context, canonRoot, canonWT, src, dst string, depth int, state *worktreeCopyState) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if depth > state.limits.maxDepth {
		return fmt.Errorf("copy depth exceeds limit (%d)", state.limits.maxDepth)
	}

	linfo, err := os.Lstat(src)
	if err != nil {
		return err
	}
	isSymlink := linfo.Mode()&os.ModeSymlink != 0
	if isSymlink && depth > 0 {
		return fmt.Errorf("symlink is not allowed inside copied directory")
	}

	resolvedSrc, err := filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	if !isWithinDir(canonRoot, resolvedSrc) {
		return fmt.Errorf("source escapes project root")
	}
	info, err := os.Stat(resolvedSrc)
	if err != nil {
		return err
	}
	if info.IsDir() {
		if isSymlink {
			return fmt.Errorf("directory symlink is not allowed")
		}
		if depth == 0 {
			symlinkParent, err := hasSymlinkParent(canonRoot, src)
			if err != nil {
				return err
			}
			if symlinkParent {
				return fmt.Errorf("directory symlink is not allowed")
			}
		}
	}
	if !isWithinDir(canonWT, dst) {
		return fmt.Errorf("destination escapes worktree")
	}
	if info.IsDir() {
		state.entries++
		if state.entries > state.limits.maxEntries {
			return fmt.Errorf("copy entry count exceeds limit (%d)", state.limits.maxEntries)
		}
		return copyDirChecked(ctx, canonRoot, canonWT, resolvedSrc, dst, info.Mode().Perm(), depth, state)
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	state.entries++
	if state.entries > state.limits.maxEntries {
		return fmt.Errorf("copy entry count exceeds limit (%d)", state.limits.maxEntries)
	}
	return copyRegularFile(ctx, resolvedSrc, dst, canonWT, info.Mode().Perm(), info.Size(), state)
}

func copyDirChecked(ctx context.Context, canonRoot, canonWT, srcDir, dstDir string, perm fs.FileMode, depth int, state *worktreeCopyState) error {
	dirKey := canonicalPathKey(srcDir)
	if _, seen := state.visitedDirs[dirKey]; seen {
		return nil
	}
	state.visitedDirs[dirKey] = struct{}{}

	if err := os.MkdirAll(dstDir, perm|0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if entry.Name() == ".git" {
			continue
		}
		childSrc := filepath.Join(srcDir, entry.Name())
		childDst := filepath.Join(dstDir, entry.Name())
		if err := copyEntryChecked(ctx, canonRoot, canonWT, childSrc, childDst, depth+1, state); err != nil {
			var pathErr *worktreeCopyPathError
			if !errors.As(err, &pathErr) {
				if rel, relErr := filepath.Rel(canonRoot, childSrc); relErr == nil {
					return &worktreeCopyPathError{rel: filepath.ToSlash(rel), err: err}
				}
			}
			return err
		}
	}
	return nil
}

func copyRegularFile(ctx context.Context, src, dst, canonWT string, perm fs.FileMode, expectedSize int64, state *worktreeCopyState) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	remaining := state.limits.maxBytes - state.bytesCopied
	if remaining < 0 {
		remaining = 0
	}
	if expectedSize > remaining {
		return fmt.Errorf("copy total size exceeds limit (%d bytes)", state.limits.maxBytes)
	}

	parent := filepath.Dir(dst)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	if resolvedParent, err := filepath.EvalSymlinks(parent); err != nil || !isWithinDir(canonWT, resolvedParent) {
		return fmt.Errorf("destination parent escapes worktree")
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	// Remove any existing destination symlink before creating the file.
	if st, err := os.Lstat(dst); err == nil && st.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(dst); err != nil {
			return err
		}
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(out, ctxReader{ctx: ctx, r: io.LimitReader(in, remaining+1)})
	if copyErr != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return copyErr
	}
	if written > remaining {
		_ = out.Close()
		_ = os.Remove(dst)
		return fmt.Errorf("copy total size exceeds limit (%d bytes)", state.limits.maxBytes)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	state.bytesCopied += written
	return nil
}

type compiledGlobSegment struct {
	raw          string
	isDoubleStar bool
	isWildcard   bool
}

func (s compiledGlobSegment) matchSegment(seg string) bool {
	if !s.isWildcard {
		return s.raw == seg
	}
	ok, err := path.Match(s.raw, seg)
	return err == nil && ok
}

type compiledWorktreeGlob struct {
	segments        []compiledGlobSegment
	staticPrefix    string
	hasDoubleStar   bool
	firstDoubleStar int
}

func validPathMatchSegment(seg string) bool {
	// path.Match validates the full pattern syntax before returning a non-match,
	// sharing the exact same syntax rules as matchSegment.
	_, err := path.Match(seg, "")
	return err == nil
}

func compileWorktreeGlobs(patterns []string) []compiledWorktreeGlob {
	compiled := make([]compiledWorktreeGlob, 0, len(patterns))
	for _, pattern := range patterns {
		rawSegs := strings.Split(pattern, "/")
		segs := make([]compiledGlobSegment, 0, len(rawSegs))
		valid := true
		hasDoubleStar := false
		firstDoubleStar := -1
		firstWildcard := -1
		for _, raw := range rawSegs {
			if raw == "" || raw == "." {
				valid = false
				break
			}
			if raw == "**" {
				if len(segs) > 0 && segs[len(segs)-1].isDoubleStar {
					continue
				}
				if firstWildcard == -1 {
					firstWildcard = len(segs)
				}
				if !hasDoubleStar {
					hasDoubleStar = true
					firstDoubleStar = len(segs)
				}
				segs = append(segs, compiledGlobSegment{raw: "**", isDoubleStar: true, isWildcard: true})
				continue
			}
			isWild := strings.ContainsAny(raw, "*?[")
			if isWild {
				if !validPathMatchSegment(raw) {
					valid = false
					break
				}
				if firstWildcard == -1 {
					firstWildcard = len(segs)
				}
			}
			segs = append(segs, compiledGlobSegment{raw: raw, isWildcard: isWild})
		}
		if !valid || len(segs) == 0 {
			continue
		}
		staticPrefix := ""
		if firstWildcard == -1 {
			staticPrefix = pattern
		} else if firstWildcard > 0 {
			prefixParts := make([]string, firstWildcard)
			for i := 0; i < firstWildcard; i++ {
				prefixParts[i] = segs[i].raw
			}
			staticPrefix = strings.Join(prefixParts, "/")
		}
		compiled = append(compiled, compiledWorktreeGlob{
			segments:        segs,
			staticPrefix:    staticPrefix,
			hasDoubleStar:   hasDoubleStar,
			firstDoubleStar: firstDoubleStar,
		})
	}
	return compiled
}

func dedupeWalkRoots(globs []compiledWorktreeGlob) []string {
	prefixes := make([]string, 0, len(globs))
	for _, g := range globs {
		if g.staticPrefix == "" {
			return []string{""}
		}
		prefixes = append(prefixes, g.staticPrefix)
	}
	slices.Sort(prefixes)
	roots := make([]string, 0, len(prefixes))
	for _, p := range prefixes {
		covered := false
		for _, existing := range roots {
			if p == existing || strings.HasPrefix(p, existing+"/") {
				covered = true
				break
			}
		}
		if !covered {
			roots = append(roots, p)
		}
	}
	return roots
}

func resolveStaticWalkRoot(canonRoot, prefix string) (string, bool) {
	if prefix == "" {
		return canonRoot, true
	}
	parts := strings.Split(prefix, "/")
	cur := canonRoot
	for i, part := range parts {
		if part == "" || part == "." || part == ".." || part == ".git" {
			return "", false
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			return "", false
		}
		if i < len(parts)-1 && !info.IsDir() {
			// Intermediate components must be real directories (not symlinks or files),
			// matching filepath.WalkDir(canonRoot) which does not follow directory symlinks.
			return "", false
		}
	}
	return cur, true
}

func collectWorktreeGlobMatches(ctx context.Context, canonRoot string, globPatterns []string, matchedSet map[string]struct{}, onVisit func(relSlash string)) error {
	compiled := compileWorktreeGlobs(globPatterns)
	if len(compiled) == 0 {
		return nil
	}
	wantNodeModules := false
	for _, g := range globPatterns {
		if strings.Contains(g, "node_modules") {
			wantNodeModules = true
			break
		}
	}
	walkRoots := dedupeWalkRoots(compiled)
	for _, rootPrefix := range walkRoots {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		startDir, ok := resolveStaticWalkRoot(canonRoot, rootPrefix)
		if !ok {
			continue
		}
		err := filepath.WalkDir(startDir, func(p string, d fs.DirEntry, walkErr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if walkErr != nil {
				return nil
			}
			if p == canonRoot {
				return nil
			}
			name := d.Name()
			if name == ".git" {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if name == "node_modules" && !wantNodeModules && d.IsDir() {
				return filepath.SkipDir
			}
			rel, rerr := filepath.Rel(canonRoot, p)
			if rerr != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			if onVisit != nil {
				onVisit(relSlash)
			}
			pathSegs := strings.Split(relSlash, "/")
			matched := false
			for i := range compiled {
				if compiled[i].match(pathSegs) {
					matchedSet[relSlash] = struct{}{}
					matched = true
					if d.IsDir() {
						// Copying the matched directory copies its subtree once.
						return filepath.SkipDir
					}
					break
				}
			}
			if !matched && d.IsDir() {
				canDescend := false
				for i := range compiled {
					if compiled[i].canMatchDescendant(pathSegs) {
						canDescend = true
						break
					}
				}
				if !canDescend {
					return filepath.SkipDir
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// match matches a pre-split relative path against the compiled glob in linear
// time without exponential backtracking across multiple '**' segments.
func (g compiledWorktreeGlob) match(segs []string) bool {
	pat := g.segments
	pi, si := 0, 0
	starIdx := -1
	matchIdx := 0
	for si < len(segs) {
		if pi < len(pat) && pat[pi].isDoubleStar {
			if pi == len(pat)-1 {
				return true
			}
			starIdx = pi
			matchIdx = si
			pi++
		} else if pi < len(pat) && pat[pi].matchSegment(segs[si]) {
			pi++
			si++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
		} else {
			return false
		}
	}
	for pi < len(pat) && pat[pi].isDoubleStar {
		pi++
	}
	return pi == len(pat)
}

// canMatchDescendant reports whether g can match any strict descendant of the
// directory represented by dirSegs.
func (g compiledWorktreeGlob) canMatchDescendant(dirSegs []string) bool {
	if !g.hasDoubleStar {
		if len(dirSegs) >= len(g.segments) {
			return false
		}
		for i, seg := range dirSegs {
			if !g.segments[i].matchSegment(seg) {
				return false
			}
		}
		return true
	}
	limit := min(len(dirSegs), g.firstDoubleStar)
	for i := 0; i < limit; i++ {
		if !g.segments[i].matchSegment(dirSegs[i]) {
			return false
		}
	}
	return true
}
