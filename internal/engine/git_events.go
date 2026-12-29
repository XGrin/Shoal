package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/toolkind"
	"github.com/google/uuid"
)

const (
	gitEventStartProbeTimeout  = 1500 * time.Millisecond
	gitEventFinishProbeTimeout = 2000 * time.Millisecond
)

type gitCandidateOp struct {
	action        protocol.GitEventAction
	dir           string
	targetBranch  string
	createdBranch bool
	remoteArg     string
	refspecArg    string
	prTitleArg    string
}

type gitRepoBaseline struct {
	headSHA     string
	branch      string
	upstream    string
	upstreamSHA string
	validRepo   bool
}

type gitBeforeSnapshot struct {
	dir              string
	ops              []gitCandidateOp
	headSHA          string
	branch           string
	upstream         string
	upstreamSHA      string
	targetBranchSHAs map[string]string
	validRepo        bool
}

type gitAfterSnapshot struct {
	headSHA       string
	shortSHA      string
	commitMessage string
	branch        string
	upstream      string
	upstreamSHA   string
	validRepo     bool
}

// splitShellSegments splits a shell command line into top-level command segments separated
// by &&, ||, ;, or newlines, respecting single/double quotes and backslash escapes.
func splitShellSegments(cmd string) [][]string {
	var segments [][]string
	var curArgs []string
	var cur strings.Builder
	hasToken := false

	flushToken := func() {
		if hasToken {
			curArgs = append(curArgs, cur.String())
			cur.Reset()
			hasToken = false
		}
	}
	flushSegment := func() {
		flushToken()
		if len(curArgs) > 0 {
			segments = append(segments, curArgs)
			curArgs = nil
		}
	}

	inSingle := false
	inDouble := false
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if inSingle {
			if ch == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(ch)
			}
			continue
		}
		if inDouble {
			if ch == '\\' && i+1 < len(cmd) {
				next := cmd[i+1]
				if next == '"' || next == '\\' || next == '$' || next == '`' || next == '\n' {
					cur.WriteByte(next)
					i++
					continue
				}
			}
			if ch == '"' {
				inDouble = false
			} else {
				cur.WriteByte(ch)
			}
			continue
		}
		switch ch {
		case '\\':
			if i+1 < len(cmd) {
				if cmd[i+1] == '\n' {
					i++
					continue
				}
				cur.WriteByte(cmd[i+1])
				hasToken = true
				i++
			}
		case '\'':
			inSingle = true
			hasToken = true
		case '"':
			inDouble = true
			hasToken = true
		case ' ', '\t', '\r':
			flushToken()
		case '\n', ';':
			flushSegment()
		case '&':
			if i+1 < len(cmd) && cmd[i+1] == '&' {
				flushSegment()
				i++
			} else {
				flushSegment()
			}
		case '|':
			if i+1 < len(cmd) && cmd[i+1] == '|' {
				flushSegment()
				i++
			} else {
				// Pipeline boundary; separate segment so `git commit ... | tee ...` still inspects git commit.
				flushSegment()
			}
		default:
			cur.WriteByte(ch)
			hasToken = true
		}
	}
	flushSegment()
	return segments
}

func isEnvAssignment(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		c := tok[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9' && i > 0) || c == '_') {
			return false
		}
	}
	return true
}

func stripEnvAndWrappers(args []string) []string {
	i := 0
	for i < len(args) {
		if isEnvAssignment(args[i]) {
			i++
			continue
		}
		if args[i] == "env" {
			i++
			for i < len(args) && (isEnvAssignment(args[i]) || strings.HasPrefix(args[i], "-")) {
				i++
			}
			continue
		}
		if args[i] == "command" {
			i++
			continue
		}
		break
	}
	return args[i:]
}

func resolveCommandDir(baseCWD, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "$`*?~") {
		return ""
	}
	if filepath.IsAbs(raw) {
		return filepath.Clean(raw)
	}
	if baseCWD == "" {
		return ""
	}
	return filepath.Clean(filepath.Join(baseCWD, raw))
}

func extractGitCandidates(command, sessionCWD string) []gitCandidateOp {
	if strings.TrimSpace(command) == "" {
		return nil
	}
	segments := splitShellSegments(command)
	curDir := filepath.Clean(sessionCWD)
	if sessionCWD == "" {
		curDir = ""
	}
	var ops []gitCandidateOp
	for _, rawSeg := range segments {
		args := stripEnvAndWrappers(rawSeg)
		if len(args) == 0 {
			continue
		}
		cmdName := filepath.Base(args[0])
		if cmdName == "cd" && len(args) >= 2 {
			if next := resolveCommandDir(curDir, args[1]); next != "" {
				curDir = next
			}
			continue
		}
		if cmdName == "git" {
			if op, ok := parseGitCommand(args[1:], curDir); ok {
				ops = append(ops, op)
			}
			continue
		}
		if cmdName == "gh" {
			if op, ok := parseGHCommand(args[1:], curDir); ok {
				ops = append(ops, op)
			}
			continue
		}
	}
	return ops
}

func parseGitCommand(args []string, baseDir string) (gitCandidateOp, bool) {
	dir := baseDir
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "-C" && i+1 < len(args) {
			if next := resolveCommandDir(dir, args[i+1]); next != "" {
				dir = next
			}
			i += 2
			continue
		}
		if strings.HasPrefix(a, "-C") && len(a) > 2 {
			if next := resolveCommandDir(dir, a[2:]); next != "" {
				dir = next
			}
			i++
			continue
		}
		if a == "-c" || a == "--git-dir" || a == "--work-tree" || a == "--namespace" {
			i += 2
			continue
		}
		if strings.HasPrefix(a, "-") {
			if a == "--help" || a == "-h" || a == "--version" {
				return gitCandidateOp{}, false
			}
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return gitCandidateOp{}, false
	}
	sub := args[i]
	rest := args[i+1:]
	for _, a := range rest {
		if a == "--help" || a == "-h" || a == "--dry-run" {
			return gitCandidateOp{}, false
		}
	}

	switch sub {
	case "commit":
		return gitCandidateOp{action: protocol.GitEventCommit, dir: dir}, true
	case "push":
		for _, a := range rest {
			if a == "-n" || a == "--dry-run" {
				return gitCandidateOp{}, false
			}
		}
		op := gitCandidateOp{action: protocol.GitEventPush, dir: dir}
		var positional []string
		skipNext := false
		for _, a := range rest {
			if skipNext {
				skipNext = false
				continue
			}
			if a == "--" {
				break
			}
			if a == "--repo" || a == "--receive-pack" || a == "--exec" || a == "-o" || a == "--push-option" {
				skipNext = true
				continue
			}
			if strings.HasPrefix(a, "-") {
				continue
			}
			positional = append(positional, a)
		}
		if len(positional) >= 1 {
			op.remoteArg = positional[0]
		}
		if len(positional) >= 2 {
			op.refspecArg = positional[1]
		}
		return op, true
	case "switch":
		op := gitCandidateOp{action: protocol.GitEventSwitch, dir: dir}
		for idx := 0; idx < len(rest); idx++ {
			a := rest[idx]
			if a == "--" {
				break
			}
			if a == "-c" || a == "-C" || a == "--create" || a == "--force-create" {
				op.createdBranch = true
				if idx+1 < len(rest) && !strings.HasPrefix(rest[idx+1], "-") {
					op.targetBranch = rest[idx+1]
					idx++
				}
				continue
			}
			if strings.HasPrefix(a, "--create=") {
				op.createdBranch = true
				op.targetBranch = strings.TrimPrefix(a, "--create=")
				continue
			}
			if strings.HasPrefix(a, "--force-create=") {
				op.createdBranch = true
				op.targetBranch = strings.TrimPrefix(a, "--force-create=")
				continue
			}
			if a == "--orphan" {
				op.createdBranch = true
				if idx+1 < len(rest) && !strings.HasPrefix(rest[idx+1], "-") {
					op.targetBranch = rest[idx+1]
					idx++
				}
				continue
			}
			if strings.HasPrefix(a, "-") {
				continue
			}
			if op.targetBranch == "" {
				op.targetBranch = a
			}
		}
		if op.targetBranch == "" {
			return gitCandidateOp{}, false
		}
		return op, true
	case "checkout":
		// Reject file checkouts like `git checkout -- file` or `git checkout HEAD -- file`.
		for _, a := range rest {
			if a == "--" {
				return gitCandidateOp{}, false
			}
		}
		op := gitCandidateOp{action: protocol.GitEventSwitch, dir: dir}
		for idx := 0; idx < len(rest); idx++ {
			a := rest[idx]
			if a == "-b" || a == "-B" || a == "--orphan" {
				op.createdBranch = true
				if idx+1 < len(rest) && !strings.HasPrefix(rest[idx+1], "-") {
					op.targetBranch = rest[idx+1]
					idx++
				}
				continue
			}
			if a == "-p" || a == "--patch" || a == "--ours" || a == "--theirs" {
				return gitCandidateOp{}, false
			}
			if strings.HasPrefix(a, "-") {
				continue
			}
			if op.targetBranch == "" {
				op.targetBranch = a
			}
		}
		if op.targetBranch == "" {
			return gitCandidateOp{}, false
		}
		return op, true
	default:
		return gitCandidateOp{}, false
	}
}

func parseGHCommand(args []string, baseDir string) (gitCandidateOp, bool) {
	if len(args) < 2 || args[0] != "pr" || args[1] != "create" {
		return gitCandidateOp{}, false
	}
	rest := args[2:]
	op := gitCandidateOp{action: protocol.GitEventPRCreate, dir: baseDir}
	for idx := 0; idx < len(rest); idx++ {
		a := rest[idx]
		if a == "--dry-run" || a == "--help" || a == "-h" {
			return gitCandidateOp{}, false
		}
		if (a == "--title" || a == "-t") && idx+1 < len(rest) {
			op.prTitleArg = strings.TrimSpace(rest[idx+1])
			idx++
			continue
		}
		if strings.HasPrefix(a, "--title=") {
			op.prTitleArg = strings.TrimSpace(strings.TrimPrefix(a, "--title="))
		}
	}
	return op, true
}

func (e *Engine) probeGitBefore(dir string, ops []gitCandidateOp) gitBeforeSnapshot {
	snap := gitBeforeSnapshot{
		dir:              dir,
		ops:              ops,
		targetBranchSHAs: make(map[string]string),
	}
	if dir == "" {
		return snap
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return snap
	}
	hooks, err := e.emptyHooksDir()
	if err != nil {
		return snap
	}
	ctx, cancel := context.WithTimeout(e.baseCtx, gitEventStartProbeTimeout)
	defer cancel()

	top, err := panelGit(ctx, dir, hooks, "", "rev-parse", "--show-toplevel")
	if err != nil || strings.TrimSpace(top) == "" {
		return snap
	}
	snap.validRepo = true
	if sha, err := panelGit(ctx, dir, hooks, "", "rev-parse", "HEAD"); err == nil {
		snap.headSHA = strings.TrimSpace(sha)
	}
	if br, err := panelGit(ctx, dir, hooks, "", "symbolic-ref", "--short", "HEAD"); err == nil {
		snap.branch = strings.TrimSpace(br)
	}
	if up, err := panelGit(ctx, dir, hooks, "", "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); err == nil {
		snap.upstream = strings.TrimSpace(up)
		if upSHA, err := panelGit(ctx, dir, hooks, "", "rev-parse", "@{u}"); err == nil {
			snap.upstreamSHA = strings.TrimSpace(upSHA)
		}
	}
	for _, op := range ops {
		if op.action == protocol.GitEventSwitch && op.targetBranch != "" {
			if sha, err := panelGit(ctx, dir, hooks, "", "rev-parse", "--verify", "refs/heads/"+op.targetBranch); err == nil {
				snap.targetBranchSHAs[op.targetBranch] = strings.TrimSpace(sha)
			}
		}
	}
	return snap
}

func (e *Engine) probeGitAfter(dir string) gitAfterSnapshot {
	snap := gitAfterSnapshot{}
	if dir == "" {
		return snap
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return snap
	}
	hooks, err := e.emptyHooksDir()
	if err != nil {
		return snap
	}
	ctx, cancel := context.WithTimeout(e.baseCtx, gitEventFinishProbeTimeout)
	defer cancel()

	top, err := panelGit(ctx, dir, hooks, "", "rev-parse", "--show-toplevel")
	if err != nil || strings.TrimSpace(top) == "" {
		return snap
	}
	snap.validRepo = true
	if out, err := panelGit(ctx, dir, hooks, "", "log", "-1", "--format=%H%x00%h%x00%s", "HEAD"); err == nil {
		parts := strings.SplitN(strings.TrimRight(out, "\r\n"), "\x00", 3)
		if len(parts) == 3 {
			snap.headSHA = strings.TrimSpace(parts[0])
			snap.shortSHA = strings.TrimSpace(parts[1])
			snap.commitMessage = strings.TrimSpace(parts[2])
		}
	}
	if snap.headSHA == "" {
		if sha, err := panelGit(ctx, dir, hooks, "", "rev-parse", "HEAD"); err == nil {
			snap.headSHA = strings.TrimSpace(sha)
		}
	}
	if snap.shortSHA == "" && snap.headSHA != "" {
		snap.shortSHA = snap.headSHA[:min(7, len(snap.headSHA))]
	}
	if br, err := panelGit(ctx, dir, hooks, "", "symbolic-ref", "--short", "HEAD"); err == nil {
		snap.branch = strings.TrimSpace(br)
	}
	if up, err := panelGit(ctx, dir, hooks, "", "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); err == nil {
		snap.upstream = strings.TrimSpace(up)
		if upSHA, err := panelGit(ctx, dir, hooks, "", "rev-parse", "@{u}"); err == nil {
			snap.upstreamSHA = strings.TrimSpace(upSHA)
		}
	}
	return snap
}

func (e *Engine) countGitCommitsBetween(dir, fromSHA, toSHA string) *int {
	if dir == "" || fromSHA == "" || toSHA == "" || fromSHA == toSHA {
		return nil
	}
	hooks, err := e.emptyHooksDir()
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(e.baseCtx, gitEventFinishProbeTimeout)
	defer cancel()
	out, err := panelGit(ctx, dir, hooks, "", "rev-list", "--count", fromSHA+".."+toSHA)
	if err != nil {
		return nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || n <= 0 {
		return nil
	}
	return &n
}

var (
	gitPushRangeRe             = regexp.MustCompile(`(?m)^\s+([0-9a-f]{6,40})\.\.([0-9a-f]{6,40})\s+(\S+)\s+->\s+(\S+)`)
	gitPushForceRe             = regexp.MustCompile(`(?m)^\s+\+\s+[0-9a-f]{6,40}\.\.\.[0-9a-f]{6,40}\s+(\S+)\s+->\s+(\S+)`)
	gitPushNewBranchRe         = regexp.MustCompile(`(?m)^\s*\*\s+\[new branch\]\s+(\S+)\s+->\s+(\S+)`)
	gitPushPorcelainFFRe       = regexp.MustCompile(`(?m)^ \t\S+:(\S+)\t([0-9a-f]{6,40})\.\.([0-9a-f]{6,40})`)
	gitPushPorcelainForceRe    = regexp.MustCompile(`(?m)^\+\t\S+:(\S+)\t([0-9a-f]{6,40})\.\.\.([0-9a-f]{6,40})`)
	gitPushPorcelainNewRe      = regexp.MustCompile(`(?m)^\*\t\S+:(\S+)\t\[new (?:branch|tag)\]`)
	gitPushPorcelainUpToDateRe = regexp.MustCompile(`(?m)^=\t`)
	gitPushToRe                = regexp.MustCompile(`(?m)^To\s+(\S+)`)
	ghPRURLRe                  = regexp.MustCompile(`https?://[^\s<>"')]+/pull/(\d+)\b`)
)

func trimRefPrefix(ref string) string {
	ref = strings.TrimPrefix(ref, "refs/heads/")
	ref = strings.TrimPrefix(ref, "refs/tags/")
	return ref
}

func parseGitPushInfo(op gitCandidateOp, output string, before gitBeforeSnapshot, after gitAfterSnapshot, countFn func(from, to string) *int) (remote string, count *int, pushed bool) {
	var rangeOld, rangeNew, dstBranch string
	outputShowsMutation := false

	switch {
	case gitPushRangeRe.MatchString(output):
		m := gitPushRangeRe.FindStringSubmatch(output)
		rangeOld, rangeNew, dstBranch = m[1], m[2], trimRefPrefix(m[4])
		outputShowsMutation = true
	case gitPushPorcelainFFRe.MatchString(output):
		m := gitPushPorcelainFFRe.FindStringSubmatch(output)
		dstBranch, rangeOld, rangeNew = trimRefPrefix(m[1]), m[2], m[3]
		outputShowsMutation = true
	case gitPushNewBranchRe.MatchString(output):
		m := gitPushNewBranchRe.FindStringSubmatch(output)
		dstBranch = trimRefPrefix(m[2])
		outputShowsMutation = true
	case gitPushPorcelainNewRe.MatchString(output):
		m := gitPushPorcelainNewRe.FindStringSubmatch(output)
		dstBranch = trimRefPrefix(m[1])
		outputShowsMutation = true
	case gitPushForceRe.MatchString(output):
		m := gitPushForceRe.FindStringSubmatch(output)
		dstBranch = trimRefPrefix(m[2])
		outputShowsMutation = true
	case gitPushPorcelainForceRe.MatchString(output):
		m := gitPushPorcelainForceRe.FindStringSubmatch(output)
		dstBranch = trimRefPrefix(m[1])
		outputShowsMutation = true
	}

	upstreamChanged := before.upstreamSHA != "" && after.upstreamSHA != "" && before.upstreamSHA != after.upstreamSHA
	upstreamCreated := before.upstreamSHA == "" && after.upstreamSHA != ""

	// Strict no-false-positive gate: reject explicit no-op outputs ("Everything up-to-date",
	// porcelain "=\t... [up to date]") and silent no-op pushes (`git push -q`) unless we have
	// verifiable evidence of a ref update from output or tracked upstream SHA movement.
	if !outputShowsMutation {
		if strings.Contains(output, "Everything up-to-date") ||
			strings.Contains(output, "[up to date]") ||
			gitPushPorcelainUpToDateRe.MatchString(output) {
			return "", nil, false
		}
		if !upstreamChanged && !upstreamCreated {
			return "", nil, false
		}
	}

	// Determine target remote/branch label.
	switch {
	case op.remoteArg != "" && dstBranch != "":
		remote = op.remoteArg + "/" + dstBranch
	case after.upstream != "":
		remote = after.upstream
	case op.remoteArg != "" && op.refspecArg != "":
		ref := op.refspecArg
		if _, rhs, ok := strings.Cut(ref, ":"); ok && rhs != "" {
			ref = rhs
		}
		ref = trimRefPrefix(ref)
		if ref == "HEAD" && after.branch != "" {
			ref = after.branch
		}
		remote = op.remoteArg + "/" + ref
	case op.remoteArg != "" && after.branch != "":
		remote = op.remoteArg + "/" + after.branch
	case op.remoteArg != "":
		remote = op.remoteArg
	case dstBranch != "":
		remote = "origin/" + dstBranch
	case after.branch != "":
		remote = "origin/" + after.branch
	default:
		if m := gitPushToRe.FindStringSubmatch(output); len(m) == 2 {
			remote = m[1]
		}
	}

	// Exact commit count verification: only report when provable via git rev-list.
	if upstreamChanged {
		count = countFn(before.upstreamSHA, after.upstreamSHA)
	}
	if count == nil && rangeOld != "" && rangeNew != "" {
		count = countFn(rangeOld, rangeNew)
	}

	if remote == "" {
		return "", nil, false
	}
	return remote, count, true
}

func parseGHPRCreate(op gitCandidateOp, output string) (protocol.GitEventPayload, bool) {
	m := ghPRURLRe.FindStringSubmatch(output)
	if len(m) < 2 {
		return protocol.GitEventPayload{}, false
	}
	num, err := strconv.Atoi(m[1])
	if err != nil || num <= 0 {
		return protocol.GitEventPayload{}, false
	}
	return protocol.GitEventPayload{
		Action:   protocol.GitEventPRCreate,
		PRNumber: num,
		PRTitle:  op.prTitleArg,
		PRURL:    m[0],
	}, true
}

func (e *Engine) seedGitBaseline(ls *liveSession) {
	if ls == nil {
		return
	}
	ls.mu.Lock()
	cwd := ls.cwd
	ls.mu.Unlock()
	if cwd == "" {
		return
	}
	dir := filepath.Clean(cwd)
	snap := e.probeGitBefore(dir, nil)
	if !snap.validRepo {
		return
	}
	ls.mu.Lock()
	if ls.lastGitState == nil {
		ls.lastGitState = make(map[string]gitRepoBaseline)
	}
	ls.lastGitState[dir] = gitRepoBaseline{
		headSHA:     snap.headSHA,
		branch:      snap.branch,
		upstream:    snap.upstream,
		upstreamSHA: snap.upstreamSHA,
		validRepo:   true,
	}
	ls.mu.Unlock()
}

func (e *Engine) onToolStartedForGitEvents(ls *liveSession, toolKey string, tool *harness.ToolInfo) {
	if ls == nil || tool == nil || tool.Command == "" {
		return
	}
	if toolkind.Classify(tool.Category, tool.Name, tool.Command) != toolkind.ClassCommand {
		return
	}
	ls.mu.Lock()
	cwd := ls.cwd
	ls.mu.Unlock()
	ops := extractGitCandidates(tool.Command, cwd)
	if len(ops) == 0 {
		return
	}
	dir := ops[0].dir
	if dir == "" {
		dir = cwd
	}
	dir = filepath.Clean(dir)
	snap := e.probeGitBefore(dir, ops)
	ls.mu.Lock()
	if prev, ok := ls.lastGitState[dir]; ok && prev.validRepo {
		// If the fast subprocess already mutated the repo before EventToolStarted was
		// consumed from the async provider channel, anchor on the last observed baseline
		// so we never compare post-command state against itself.
		if !snap.validRepo || snap.headSHA != prev.headSHA || snap.branch != prev.branch || snap.upstreamSHA != prev.upstreamSHA {
			snap.headSHA = prev.headSHA
			snap.branch = prev.branch
			snap.upstream = prev.upstream
			snap.upstreamSHA = prev.upstreamSHA
			snap.targetBranchSHAs = make(map[string]string)
			snap.validRepo = true
		}
	}
	if ls.gitSnapshots == nil {
		ls.gitSnapshots = make(map[string]gitBeforeSnapshot)
	}
	ls.gitSnapshots[toolKey] = snap
	ls.mu.Unlock()
}

func (e *Engine) onToolCompletedForGitEvents(ls *liveSession, turnID, toolKey string, tool *harness.ToolInfo) {
	if ls == nil || turnID == "" || tool == nil {
		return
	}
	ls.mu.Lock()
	before, hadSnap := ls.gitSnapshots[toolKey]
	if hadSnap {
		delete(ls.gitSnapshots, toolKey)
	}
	cwd := ls.cwd
	ls.mu.Unlock()

	// Strict no-false-positive gate: command must have succeeded with exit code 0.
	if strings.ToLower(strings.TrimSpace(tool.Status)) != "completed" {
		return
	}
	if tool.ExitCode != nil && *tool.ExitCode != 0 {
		return
	}
	if !hadSnap {
		if tool.Command == "" || toolkind.Classify(tool.Category, tool.Name, tool.Command) != toolkind.ClassCommand {
			return
		}
		ops := extractGitCandidates(tool.Command, cwd)
		if len(ops) == 0 {
			// Keep the session's Git baseline current when non-milestone git commands
			// (such as git pull, merge, rebase, or reset) mutate HEAD or upstream refs.
			e.refreshGitBaselineAfterOtherCommand(ls, cwd, tool.Command)
			return
		}
		dir := ops[0].dir
		if dir == "" {
			dir = cwd
		}
		dir = filepath.Clean(dir)
		before = gitBeforeSnapshot{dir: dir, ops: ops, targetBranchSHAs: make(map[string]string)}
		ls.mu.Lock()
		if prev, ok := ls.lastGitState[dir]; ok && prev.validRepo {
			before.headSHA = prev.headSHA
			before.branch = prev.branch
			before.upstream = prev.upstream
			before.upstreamSHA = prev.upstreamSHA
			before.validRepo = true
		}
		ls.mu.Unlock()
	}
	if len(before.ops) == 0 {
		return
	}

	dir := before.dir
	if dir == "" {
		dir = cwd
	}
	dir = filepath.Clean(dir)
	after := e.probeGitAfter(dir)
	if after.validRepo {
		ls.mu.Lock()
		if ls.lastGitState == nil {
			ls.lastGitState = make(map[string]gitRepoBaseline)
		}
		ls.lastGitState[dir] = gitRepoBaseline{
			headSHA:     after.headSHA,
			branch:      after.branch,
			upstream:    after.upstream,
			upstreamSHA: after.upstreamSHA,
			validRepo:   true,
		}
		ls.mu.Unlock()
	}

	var events []protocol.GitEventPayload
	emittedAction := map[protocol.GitEventAction]bool{}
	switchedBranch := false
	hasSwitchOp := false
	var switchedTarget string
	for _, op := range before.ops {
		if op.action == protocol.GitEventSwitch {
			hasSwitchOp = true
			switchedTarget = op.targetBranch
		}
	}

	for _, op := range before.ops {
		switch op.action {
		case protocol.GitEventSwitch:
			if emittedAction[protocol.GitEventSwitch] || !after.validRepo || after.branch == "" {
				continue
			}
			// Verify the branch actually changed (or a brand-new branch was created and checked out).
			branchChanged := before.validRepo && after.branch != before.branch
			createdNew := op.createdBranch && after.branch == op.targetBranch && before.targetBranchSHAs[op.targetBranch] == ""
			if !branchChanged && !createdNew {
				continue
			}
			emittedAction[protocol.GitEventSwitch] = true
			switchedBranch = true
			events = append(events, protocol.GitEventPayload{
				Action:        protocol.GitEventSwitch,
				Branch:        after.branch,
				CreatedBranch: op.createdBranch && before.targetBranchSHAs[after.branch] == "",
				ToolCallID:    tool.ToolCallID,
			})

		case protocol.GitEventCommit:
			if emittedAction[protocol.GitEventCommit] || !after.validRepo || after.headSHA == "" {
				continue
			}
			// Must prove HEAD changed relative to pre-command HEAD (and not solely due to switching to an existing branch tip).
			if before.validRepo && after.headSHA == before.headSHA {
				continue
			}
			if hasSwitchOp && switchedTarget != "" {
				if prevTargetSHA := before.targetBranchSHAs[switchedTarget]; prevTargetSHA != "" && prevTargetSHA == after.headSHA {
					continue
				}
			}
			if !before.validRepo && !strings.Contains(tool.Output, "[") {
				continue
			}
			short := after.shortSHA
			if short == "" && len(after.headSHA) >= 7 {
				short = after.headSHA[:7]
			}
			emittedAction[protocol.GitEventCommit] = true
			events = append(events, protocol.GitEventPayload{
				Action:        protocol.GitEventCommit,
				CommitSHA:     after.headSHA,
				ShortSHA:      short,
				CommitMessage: after.commitMessage,
				Branch:        after.branch,
				ToolCallID:    tool.ToolCallID,
			})

		case protocol.GitEventPush:
			if emittedAction[protocol.GitEventPush] || !after.validRepo {
				continue
			}
			remote, count, ok := parseGitPushInfo(op, tool.Output, before, after, func(from, to string) *int {
				return e.countGitCommitsBetween(dir, from, to)
			})
			if !ok {
				continue
			}
			emittedAction[protocol.GitEventPush] = true
			events = append(events, protocol.GitEventPayload{
				Action:     protocol.GitEventPush,
				Remote:     remote,
				Branch:     after.branch,
				PushCount:  count,
				ToolCallID: tool.ToolCallID,
			})

		case protocol.GitEventPRCreate:
			if emittedAction[protocol.GitEventPRCreate] {
				continue
			}
			ev, ok := parseGHPRCreate(op, tool.Output)
			if !ok {
				continue
			}
			ev.ToolCallID = tool.ToolCallID
			emittedAction[protocol.GitEventPRCreate] = true
			events = append(events, ev)
		}
	}

	for idx, ge := range events {
		payload, err := json.Marshal(ge)
		if err != nil {
			continue
		}
		itemID := fmt.Sprintf("git-%s-%d", uuid.NewString()[:8], idx)
		committed, err := e.store.UpsertItemAndEventTx(protocol.Item{
			ID:        itemID,
			SessionID: ls.sessionID,
			TurnID:    turnID,
			Kind:      protocol.ItemGitEvent,
			Status:    "completed",
			Payload:   payload,
		}, protocol.EventGitEventRecorded, nil)
		if err != nil {
			slog.Warn("record git event", "session", ls.sessionID, "action", ge.Action, "error", err)
			continue
		}
		e.publish(committed)
	}

	if switchedBranch {
		e.publishProviderSession(ls.sessionID)
	}
}

func (e *Engine) refreshGitBaselineAfterOtherCommand(ls *liveSession, cwd, command string) {
	if ls == nil || cwd == "" || !strings.Contains(command, "git") {
		return
	}
	dir := filepath.Clean(cwd)
	after := e.probeGitAfter(dir)
	if !after.validRepo {
		return
	}
	ls.mu.Lock()
	if ls.lastGitState == nil {
		ls.lastGitState = make(map[string]gitRepoBaseline)
	}
	ls.lastGitState[dir] = gitRepoBaseline{
		headSHA:     after.headSHA,
		branch:      after.branch,
		upstream:    after.upstream,
		upstreamSHA: after.upstreamSHA,
		validRepo:   true,
	}
	ls.mu.Unlock()
}
