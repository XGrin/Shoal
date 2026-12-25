package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

const (
	gitDiagLimit  = 600
	prDiffCap     = 6 * 1024
	prDraftMaxTTL = 18 * time.Second
)

var urlCredRe = regexp.MustCompile(`(https?://)([^/\s@:]+:[^/\s@]+@)`)

func redactURLCredentials(s string) string {
	return urlCredRe.ReplaceAllString(s, `${1}***@`)
}

// compactGitDiagnostic retains up to gitDiagLimit bytes of sanitized non-empty stderr lines
// so downstream classifiers see key phrases (such as "rejected" or "divergent branches")
// that Git often prints after the first "To <url>" line.
func compactGitDiagnostic(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	var kept []string
	total := 0
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(redactURLCredentials(line))
		if line == "" {
			continue
		}
		sep := 0
		if len(kept) > 0 {
			sep = 1
		}
		if total+sep+len(line) > gitDiagLimit {
			rem := gitDiagLimit - total - sep
			if rem > 16 {
				kept = append(kept, truncateUTF8(line, rem)+"…")
			} else if len(kept) > 0 {
				kept[len(kept)-1] += "…"
			}
			break
		}
		kept = append(kept, line)
		total += sep + len(line)
	}
	return strings.Join(kept, "\n")
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func runGHInDir(ctx context.Context, dir, input string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_PAGER=cat", "GH_NO_UPDATE_NOTIFIER=1")
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	} else {
		cmd.Stdin = strings.NewReader("")
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, panelError("GitHub CLI (gh) is not installed on the Engine host")
		}
		return nil, panelError("无法启动 GitHub CLI")
	}
	b, readErr := io.ReadAll(io.LimitReader(pipe, panelLimit+1))
	_ = pipe.Close()
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, readErr
	}
	if len(b) > panelLimit {
		return nil, panelError("GitHub 响应超过 1 MB")
	}
	if waitErr != nil {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, panelError("operation timed out")
			}
			return nil, ctx.Err()
		}
		if diag := compactGitDiagnostic(stderr.String()); diag != "" {
			return b, panelError(diag)
		}
		return b, panelError("GitHub CLI 请求失败，请检查登录、访问权限和链接")
	}
	return b, nil
}

func validatePRBranchName(name string, git func(...string) (string, error)) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.HasPrefix(name, "-") || name == "@" || name == "HEAD" {
		return "", panelError("无效目标分支")
	}
	if _, err := git("check-ref-format", "refs/heads/"+name); err != nil {
		return "", panelError("无效目标分支")
	}
	return name, nil
}

func resolveRepoDefaultBranch(git func(...string) (string, error)) string {
	out, err := git(append([]string{"for-each-ref", "--format=%(refname)%09%(symref:short)"}, baseBranchRefSpecs...)...)
	if err != nil {
		return ""
	}
	return parseDefaultBranch(out)
}

func parsePullURLAndNumber(stdout string) (string, int) {
	var raw string
	for _, line := range strings.Split(strings.ReplaceAll(stdout, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "https://") || strings.HasPrefix(line, "http://") {
			raw = line
		}
	}
	if raw == "" {
		return "", 0
	}
	if canonical, err := protocol.GitHubURL(raw); err == nil {
		raw = canonical
	}
	var num int
	if i := strings.LastIndex(raw, "/pull/"); i >= 0 {
		tail := raw[i+len("/pull/"):]
		if slash := strings.IndexByte(tail, '/'); slash >= 0 {
			tail = tail[:slash]
		}
		num, _ = strconv.Atoi(tail)
	}
	return raw, num
}

func (e *Engine) handlePRCreate(ctx context.Context, dir string, p protocol.RepositoryRequest, git func(...string) (string, error)) (protocol.RepositoryResult, error) {
	var r protocol.RepositoryResult
	headOut, err := git("symbolic-ref", "--short", "HEAD")
	if err != nil {
		return r, panelError("当前处于分离头指针状态，请先切换到分支后再创建 PR")
	}
	headBranch := strings.TrimSpace(headOut)
	if headBranch == "" || headBranch == "HEAD" {
		return r, panelError("当前处于分离头指针状态，请先切换到分支后再创建 PR")
	}

	remoteName := ""
	if cfgOut, cfgErr := git("config", "--null", "--get-regexp", `^(user\.name|remote\..+\.(url|vcs))$`); cfgErr == nil {
		_, remoteName = parseStatusConfig(cfgOut)
	}
	baseBranch := stripRemotePrefix(p.Base, remoteName)
	if baseBranch == "" {
		baseBranch = resolveRepoDefaultBranch(git)
	}
	baseBranch, err = validatePRBranchName(baseBranch, git)
	if err != nil {
		return r, err
	}
	if headBranch == baseBranch {
		return r, panelError(fmt.Sprintf("源分支与目标分支均为 %s，无法直接创建 PR", headBranch))
	}

	title := strings.TrimSpace(p.Title)
	if title == "" || utf8.RuneCountInString(title) > 256 || strings.ContainsAny(title, "\r\n") || strings.IndexFunc(title, unicode.IsControl) >= 0 {
		return r, panelError("请输入有效的 PR 标题")
	}
	if len(p.Body) > 65536 {
		return r, panelError("PR 描述过长")
	}

	args := []string{
		"pr", "create",
		"--base", baseBranch,
		"--head", headBranch,
		"--title", title,
		"--body-file", "-",
	}
	if p.Draft {
		args = append(args, "--draft")
	}

	out, err := runGHInDir(ctx, dir, p.Body, args...)
	if err != nil {
		return r, err
	}
	r.Branch = headBranch
	r.BaseBranch = baseBranch
	r.Remote = remoteName
	r.PullURL, r.PullNumber = parsePullURLAndNumber(string(out))
	return r, nil
}

type prDraftContext struct {
	headBranch   string
	baseBranch   string
	commitMsg    string
	commits      []string
	changedFiles []string
	diffSummary  string
	sessionHint  string
	language     string
}

func (e *Engine) handlePRDraft(ctx context.Context, dir string, p protocol.RepositoryRequest, git func(...string) (string, error)) (protocol.RepositoryResult, error) {
	var r protocol.RepositoryResult
	headBranch := ""
	if out, err := git("symbolic-ref", "--short", "HEAD"); err == nil {
		headBranch = strings.TrimSpace(out)
	}
	remoteName := ""
	if cfgOut, cfgErr := git("config", "--null", "--get-regexp", `^(user\.name|remote\..+\.(url|vcs))$`); cfgErr == nil {
		_, remoteName = parseStatusConfig(cfgOut)
	}
	baseBranch := stripRemotePrefix(p.Base, remoteName)
	if baseBranch == "" {
		baseBranch = resolveRepoDefaultBranch(git)
	}
	r.Branch = headBranch
	r.BaseBranch = baseBranch
	r.Remote = remoteName

	lang := strings.ToLower(strings.TrimSpace(p.Language))
	if lang != "en" {
		lang = "zh"
	}

	dctx := prDraftContext{
		headBranch: headBranch,
		baseBranch: baseBranch,
		commitMsg:  strings.TrimSpace(p.Message),
		language:   lang,
	}

	// Gather commits ahead of the target base branch.
	if baseBranch != "" && baseBranch != headBranch {
		for _, cand := range []string{"refs/remotes/origin/" + baseBranch, "refs/heads/" + baseBranch, baseBranch} {
			if mb, err := git("merge-base", cand, "HEAD"); err == nil && strings.TrimSpace(mb) != "" {
				if logOut, err := git("log", "--no-merges", "-n", "20", "--format=%s", strings.TrimSpace(mb)+"..HEAD"); err == nil {
					for _, line := range strings.Split(strings.TrimSpace(logOut), "\n") {
						if line = strings.TrimSpace(line); line != "" {
							dctx.commits = append(dctx.commits, line)
						}
					}
				}
				break
			}
		}
	}

	// Gather changed files (prefer explicit selected paths, else working tree status).
	if len(p.Paths) > 0 {
		for _, rel := range p.Paths {
			if rel != "" {
				dctx.changedFiles = append(dctx.changedFiles, rel)
			}
		}
	} else if stOut, err := git("status", "--porcelain=v2", "--no-renames", "-z", "-uall"); err == nil {
		parsed := parsePorcelainV2Status(stOut, true)
		for _, ch := range parsed.changes {
			dctx.changedFiles = append(dctx.changedFiles, ch.Path)
		}
	}

	// Compact diff summary for AI context.
	diffArgs := []string{"diff", "HEAD", "--stat"}
	if len(p.Paths) > 0 {
		diffArgs = append(diffArgs, "--")
		diffArgs = append(diffArgs, p.Paths...)
	}
	if statOut, err := git(diffArgs...); err == nil && strings.TrimSpace(statOut) != "" {
		dctx.diffSummary, _ = harness.CapOutput(strings.TrimSpace(statOut), prDiffCap)
	}

	// Optional session context to pick the active provider/model and include session title.
	var preferredProvider protocol.Provider
	var preferredModel string
	if p.SessionID != "" {
		if ss, err := e.store.GetSession(p.SessionID); err == nil && ss.WorkspaceID == p.WorkspaceID {
			preferredProvider = ss.Provider
			preferredModel = ss.Model
			if !protocol.IsPlaceholderTitle(ss.Title) {
				dctx.sessionHint = strings.TrimSpace(ss.Title)
			}
		}
	}

	// Attempt AI-backed single-turn draft via an available read-only adapter.
	if title, body, ok := e.draftPRWithAI(ctx, dir, preferredProvider, preferredModel, dctx); ok {
		r.PRTitle = title
		r.PRBody = body
		r.DraftSource = "ai"
		return r, nil
	}

	// Deterministic fallback built from real commits, commit message, and changed files.
	r.PRTitle, r.PRBody = buildDeterministicPRDraft(dctx)
	r.DraftSource = "commits"
	return r, nil
}

func (e *Engine) draftPRWithAI(ctx context.Context, dir string, preferred protocol.Provider, model string, dctx prDraftContext) (string, string, bool) {
	if len(e.adapters) == 0 {
		return "", "", false
	}
	// Try preferred provider first, then other installed providers in deterministic order.
	order := []protocol.Provider{preferred, protocol.ProviderClaude, protocol.ProviderCodex, protocol.ProviderPi}
	seen := make(map[protocol.Provider]bool, len(e.adapters))
	var candidates []harness.Adapter
	for _, prov := range order {
		if prov == "" || seen[prov] {
			continue
		}
		if ad, ok := e.adapters[prov]; ok && ad != nil {
			seen[prov] = true
			candidates = append(candidates, ad)
		}
	}
	for prov, ad := range e.adapters {
		if ad != nil && !seen[prov] {
			seen[prov] = true
			candidates = append(candidates, ad)
		}
	}

	prompt := buildPRDraftPrompt(dctx)
	for _, ad := range candidates {
		caps := ad.Capabilities()
		if !caps.Available {
			continue
		}
		useModel := ""
		if ad.Provider() == preferred {
			useModel = model
		}
		perm := protocol.NormalizePermissionMode(protocol.PermReadOnly, caps.PermissionModes)
		draftCtx, cancel := context.WithTimeout(ctx, prDraftMaxTTL)
		sess, err := ad.Start(draftCtx, harness.StartOptions{
			CWD:            dir,
			Model:          useModel,
			PermissionMode: perm,
		})
		if err != nil {
			cancel()
			continue
		}
		raw, ok := collectSingleTurnText(draftCtx, sess, prompt)
		_ = sess.Close()
		cancel()
		if !ok {
			continue
		}
		if title, body, parsed := parsePRDraftJSON(raw); parsed {
			return title, body, true
		}
	}
	return "", "", false
}

func collectSingleTurnText(ctx context.Context, sess harness.Session, prompt string) (string, bool) {
	if err := sess.Prompt(ctx, harness.PromptInput{
		TurnID: "pr-draft",
		Text:   prompt,
	}); err != nil {
		return "", false
	}
	var delta strings.Builder
	var completed string
	for {
		select {
		case <-ctx.Done():
			_ = sess.Cancel(context.Background())
			return "", false
		case ev, ok := <-sess.Events():
			if !ok {
				out := strings.TrimSpace(completed)
				if out == "" {
					out = strings.TrimSpace(delta.String())
				}
				return out, out != ""
			}
			switch ev.Kind {
			case harness.EventMessageDelta:
				delta.WriteString(ev.Text)
			case harness.EventMessageCompleted:
				if strings.TrimSpace(ev.Text) != "" {
					completed = ev.Text
				}
			case harness.EventApprovalRequested:
				if ev.Approval != nil {
					_ = sess.RespondApproval(ctx, ev.Approval.CorrelationID, false)
				}
			case harness.EventTurnCompleted:
				out := strings.TrimSpace(completed)
				if out == "" {
					out = strings.TrimSpace(delta.String())
				}
				return out, out != ""
			case harness.EventTurnFailed, harness.EventTurnCancelled:
				return "", false
			}
		}
	}
}

func buildPRDraftPrompt(dctx prDraftContext) string {
	var b strings.Builder
	if dctx.language == "en" {
		b.WriteString("Draft a concise GitHub Pull Request title and markdown body in English based strictly on the Git context below. Do not run tools or modify files. Respond with ONLY valid JSON: {\"title\": \"...\", \"body\": \"...\"}. Keep title under 72 characters (single line) and body as concise bullet points.\n\n")
	} else {
		b.WriteString("请严格根据以下 Git 变更信息用中文起草一个简洁准确的 GitHub Pull Request 标题和 Markdown 描述。不要调用任何工具或修改文件。只输出合法 JSON：{\"title\": \"...\", \"body\": \"...\"}。标题保持单行不超过 72 个字符，描述使用简洁的项目符号列表。\n\n")
	}
	if dctx.headBranch != "" {
		fmt.Fprintf(&b, "Source branch: %s\n", dctx.headBranch)
	}
	if dctx.baseBranch != "" {
		fmt.Fprintf(&b, "Target branch: %s\n", dctx.baseBranch)
	}
	if dctx.sessionHint != "" {
		fmt.Fprintf(&b, "Task summary: %s\n", dctx.sessionHint)
	}
	if dctx.commitMsg != "" {
		fmt.Fprintf(&b, "Pending commit message: %s\n", dctx.commitMsg)
	}
	if len(dctx.commits) > 0 {
		b.WriteString("Commits:\n")
		for _, c := range dctx.commits {
			fmt.Fprintf(&b, "- %s\n", c)
		}
	}
	if len(dctx.changedFiles) > 0 {
		b.WriteString("Changed files:\n")
		limit := min(25, len(dctx.changedFiles))
		for _, f := range dctx.changedFiles[:limit] {
			fmt.Fprintf(&b, "- %s\n", f)
		}
	}
	if dctx.diffSummary != "" {
		b.WriteString("Diff summary:\n")
		b.WriteString(dctx.diffSummary)
		b.WriteByte('\n')
	}
	return b.String()
}

func parsePRDraftJSON(raw string) (string, string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", false
	}
	// Strip surrounding markdown code fence when present.
	if strings.HasPrefix(raw, "```") {
		if nl := strings.IndexByte(raw, '\n'); nl >= 0 {
			raw = raw[nl+1:]
		}
		if end := strings.LastIndex(raw, "```"); end >= 0 {
			raw = raw[:end]
		}
		raw = strings.TrimSpace(raw)
	}
	if start := strings.IndexByte(raw, '{'); start >= 0 {
		if end := strings.LastIndexByte(raw, '}'); end > start {
			raw = raw[start : end+1]
		}
	}
	var payload struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "", "", false
	}
	title := sanitizePRTitle(payload.Title)
	if title == "" {
		return "", "", false
	}
	return title, strings.TrimSpace(payload.Body), true
}

func sanitizePRTitle(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if utf8.RuneCountInString(s) > 120 {
		runes := []rune(s)
		s = string(runes[:120])
	}
	return s
}

func buildDeterministicPRDraft(dctx prDraftContext) (string, string) {
	var title string
	if dctx.commitMsg != "" {
		title = sanitizePRTitle(dctx.commitMsg)
	} else if len(dctx.commits) > 0 {
		title = sanitizePRTitle(dctx.commits[0])
	} else if dctx.sessionHint != "" {
		title = sanitizePRTitle(dctx.sessionHint)
	} else if dctx.headBranch != "" {
		clean := strings.NewReplacer("/", ": ", "-", " ", "_", " ").Replace(dctx.headBranch)
		title = sanitizePRTitle(clean)
	}
	if title == "" {
		if dctx.language == "en" {
			title = "Update changes"
		} else {
			title = "更新代码更改"
		}
	}

	var body strings.Builder
	if dctx.language == "en" {
		body.WriteString("## Summary\n")
	} else {
		body.WriteString("## 改动摘要\n")
	}
	written := 0
	if dctx.commitMsg != "" {
		first, rest, _ := strings.Cut(dctx.commitMsg, "\n")
		fmt.Fprintf(&body, "- %s\n", strings.TrimSpace(first))
		written++
		if rest = strings.TrimSpace(rest); rest != "" {
			body.WriteString(rest + "\n")
		}
	}
	for _, c := range dctx.commits {
		if written >= 10 {
			break
		}
		if dctx.commitMsg != "" && strings.HasPrefix(dctx.commitMsg, c) {
			continue
		}
		fmt.Fprintf(&body, "- %s\n", c)
		written++
	}
	if len(dctx.changedFiles) > 0 {
		if written > 0 {
			body.WriteByte('\n')
		}
		if dctx.language == "en" {
			body.WriteString("## Changed Files\n")
		} else {
			body.WriteString("## 涉及文件\n")
		}
		limit := min(12, len(dctx.changedFiles))
		for _, f := range dctx.changedFiles[:limit] {
			fmt.Fprintf(&body, "- `%s`\n", f)
		}
		if len(dctx.changedFiles) > limit {
			if dctx.language == "en" {
				fmt.Fprintf(&body, "- …and %d more files\n", len(dctx.changedFiles)-limit)
			} else {
				fmt.Fprintf(&body, "- …以及另外 %d 个文件\n", len(dctx.changedFiles)-limit)
			}
		}
	}
	return title, strings.TrimSpace(body.String())
}
