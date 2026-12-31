package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

const (
	commitDiffCap     = 32 * 1024
	commitDraftMaxTTL = 30 * time.Second
)

// The persisted title_model preference is shared by titles, commits and PRs.
// An empty model means automatic selection. A nil adapter with a model means
// the explicit choice is unavailable and only the session model may substitute.
func (e *Engine) configuredLightweightModel() (harness.Adapter, string, error) {
	org, err := e.Organization()
	if err != nil {
		return nil, "", err
	}
	choice := org.Agents.TitleModel
	if choice == nil {
		return nil, "", nil
	}
	provider := protocol.Provider(strings.TrimSpace(choice.Provider))
	model := strings.TrimSpace(choice.Model)
	ad := e.adapters[provider]
	if ad != nil {
		caps := ad.Capabilities()
		if caps.Available && !caps.AuthState.Normalized().NeedsAuth() && lightweightModelAvailable(caps, org, provider, model) {
			return ad, model, nil
		}
	}
	return nil, model, nil
}

func lightweightModelAvailable(caps protocol.Capabilities, org protocol.Organization, prov protocol.Provider, model string) bool {
	if len(caps.ModelCatalog) == 0 {
		return true
	}
	for _, m := range caps.ModelCatalog {
		if strings.TrimSpace(m.ID) == model {
			return true
		}
	}
	for _, custom := range org.Agents.CustomModels[string(prov)] {
		if strings.TrimSpace(custom) == model {
			return true
		}
	}
	return false
}

// Reserve part of the overall deadline for the session model.
func preferredDraftContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok {
		if rem := time.Until(deadline); rem >= 2*time.Second {
			return context.WithTimeout(ctx, rem*3/5)
		}
	}
	return context.WithCancel(ctx)
}

// pickLightweightModel selects a fast/lightweight model from the adapter's
// advertised catalog when available so commit/PR drafting stays snappy.
func pickLightweightModel(caps protocol.Capabilities, fallback string) string {
	keywords := []string{"haiku", "mini", "flash", "nano", "small", "fast"}
	for _, kw := range keywords {
		for _, m := range caps.ModelCatalog {
			id := strings.ToLower(strings.TrimSpace(m.ID))
			if id != "" && strings.Contains(id, kw) {
				return m.ID
			}
		}
	}
	return fallback
}

// Automatic selection retains the existing per-action provider policy.
// An explicit selection only permits fallback to the originating session.
func (e *Engine) runIsolatedDraftTurn(
	ctx context.Context,
	dir string,
	preferred protocol.Provider,
	preferredModel string,
	allowCrossProviderFallback bool,
	turnID string,
	prompt string,
	timeout time.Duration,
	parse func(raw string) bool,
) bool {
	if len(e.adapters) == 0 {
		return false
	}
	configured, model, err := e.configuredLightweightModel()
	if err != nil {
		return false
	}
	draftCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	attempt := func(ctx context.Context, ad harness.Adapter, model string) bool {
		if ctx.Err() != nil {
			return false
		}
		raw, _, err := runIsolatedDraftAttempt(ctx, ad, dir, model, turnID, prompt)
		return err == nil && parse(raw)
	}
	if model != "" {
		session := e.adapters[preferred]
		if configured != nil {
			if session == nil || (configured.Provider() == preferred && model == preferredModel) {
				return attempt(draftCtx, configured, model)
			}
			tryCtx, stop := preferredDraftContext(draftCtx)
			ok := attempt(tryCtx, configured, model)
			stop()
			if ok {
				return true
			}
		}
		if session == nil {
			return false
		}
		caps := session.Capabilities()
		return caps.Available && !caps.AuthState.Normalized().NeedsAuth() && attempt(draftCtx, session, preferredModel)
	}

	var candidates []harness.Adapter
	if !allowCrossProviderFallback && preferred != "" {
		if ad, ok := e.adapters[preferred]; ok && ad != nil {
			candidates = append(candidates, ad)
		}
	} else {
		order := []protocol.Provider{preferred, protocol.ProviderClaude, protocol.ProviderCodex, protocol.ProviderPi}
		seen := make(map[protocol.Provider]bool, len(e.adapters))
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
	}

	for _, ad := range candidates {
		if draftCtx.Err() != nil {
			return false
		}
		caps := ad.Capabilities()
		if !caps.Available {
			continue
		}
		fallbackModel := ""
		if ad.Provider() == preferred {
			fallbackModel = preferredModel
		}
		useModel := pickLightweightModel(caps, fallbackModel)
		if attempt(draftCtx, ad, useModel) {
			return true
		}
		if !allowCrossProviderFallback {
			return false
		}
	}
	return false
}

// runIsolatedDraftAttempt executes a single read-only, tool-free turn on ad
// without touching user history or provider threads.
func runIsolatedDraftAttempt(ctx context.Context, ad harness.Adapter, dir, model, turnID, prompt string) (raw string, errMsg string, err error) {
	return runIsolatedDraftAttemptWithOptions(ctx, ad, dir, model, turnID, prompt, false)
}

// runIsolatedDraftAttemptWithOptions executes a single isolated turn on ad.
// When disableTools is true, the adapter must enforce tool-free execution at its
// runtime boundary (StartOptions.DisableTools=true) and any unexpected tool
// execution event cancels and fails the turn.
func runIsolatedDraftAttemptWithOptions(ctx context.Context, ad harness.Adapter, dir, model, turnID, prompt string, disableTools bool) (raw string, errMsg string, err error) {
	caps := ad.Capabilities()
	perm := protocol.NormalizePermissionMode(protocol.PermReadOnly, caps.PermissionModes)
	startOpts := harness.StartOptions{
		CWD:            dir,
		Model:          model,
		PermissionMode: perm,
		DisableTools:   disableTools,
	}
	if disableTools {
		startOpts.ProjectTrust = protocol.ProjectTrustDeclined
	}
	sess, err := ad.Start(ctx, startOpts)
	if err != nil {
		return "", err.Error(), err
	}
	defer func() { _ = sess.Close() }()
	out, turnErr, ok := collectSingleTurnTextWithDiag(ctx, sess, turnID, prompt, disableTools)
	if !ok {
		if ctx.Err() != nil {
			return "", turnErr, ctx.Err()
		}
		if turnErr != "" {
			return "", turnErr, fmt.Errorf("%s", turnErr)
		}
		return "", "", fmt.Errorf("isolated draft turn returned no text")
	}
	return out, "", nil
}

func collectSingleTurnTextWithDiag(ctx context.Context, sess harness.Session, turnID, prompt string, disableTools bool) (string, string, bool) {
	if err := sess.Prompt(ctx, harness.PromptInput{
		TurnID: turnID,
		Text:   prompt,
	}); err != nil {
		return "", err.Error(), false
	}
	var delta strings.Builder
	var completed string
	for {
		select {
		case <-ctx.Done():
			_ = sess.Cancel(context.Background())
			return "", "", false
		case ev, ok := <-sess.Events():
			if !ok {
				out := strings.TrimSpace(completed)
				if out == "" {
					out = strings.TrimSpace(delta.String())
				}
				return out, "", out != ""
			}
			switch ev.Kind {
			case harness.EventMessageDelta:
				delta.WriteString(ev.Text)
			case harness.EventMessageCompleted:
				if strings.TrimSpace(ev.Text) != "" {
					completed = ev.Text
				}
			case harness.EventToolStarted:
				if disableTools {
					_ = sess.Cancel(context.Background())
					return "", "unexpected tool execution in tool-free turn", false
				}
			case harness.EventQuestionRequested:
				if ev.Question != nil {
					_ = ev.Question.Reply(protocol.UserQuestion{Status: "cancelled"})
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
				return out, "", out != ""
			case harness.EventTurnFailed:
				return "", strings.TrimSpace(ev.Error), false
			case harness.EventTurnCancelled:
				return "", "", false
			}
		}
	}
}

type commitDraftContext struct {
	staged        bool
	statSummary   string
	diffText      string
	untracked     []string
	recentCommits []string
	language      string
}

func (e *Engine) handleCommitDraft(ctx context.Context, dir string, p protocol.RepositoryRequest, git func(...string) (string, error), hasHead func() bool) (protocol.RepositoryResult, error) {
	var r protocol.RepositoryResult
	lang := strings.ToLower(strings.TrimSpace(p.Language))
	if lang != "en" {
		lang = "zh"
	}

	dctx := commitDraftContext{language: lang}

	// Prefer staged diff; if nothing is staged, fall back to working tree diff + untracked files.
	stagedDiff, _ := git("diff", "--cached", "--no-color", "--no-ext-diff")
	if strings.TrimSpace(stagedDiff) != "" {
		dctx.staged = true
		dctx.diffText, _ = harness.CapOutput(strings.TrimSpace(stagedDiff), commitDiffCap)
		if stat, err := git("diff", "--cached", "--stat"); err == nil {
			dctx.statSummary, _ = harness.CapOutput(strings.TrimSpace(stat), 4*1024)
		}
	} else {
		var workDiff string
		if hasHead() {
			workDiff, _ = git("diff", "HEAD", "--no-color", "--no-ext-diff")
			if stat, err := git("diff", "HEAD", "--stat"); err == nil {
				dctx.statSummary, _ = harness.CapOutput(strings.TrimSpace(stat), 4*1024)
			}
		}
		if strings.TrimSpace(workDiff) != "" {
			dctx.diffText, _ = harness.CapOutput(strings.TrimSpace(workDiff), commitDiffCap)
		}
		if stOut, err := git("status", "--porcelain=v2", "--no-renames", "-z", "-uall"); err == nil {
			parsed := parsePorcelainV2Status(stOut, true)
			for _, ch := range parsed.changes {
				if ch.Status == "?" || (!hasHead() && ch.Staged) {
					dctx.untracked = append(dctx.untracked, ch.Path)
				}
			}
		}
	}

	if dctx.diffText == "" && len(dctx.untracked) == 0 && dctx.statSummary == "" {
		return r, panelError("当前没有可用于生成提交信息的更改")
	}

	if hasHead() {
		if logOut, err := git("log", "-n", "10", "--format=%s"); err == nil {
			for _, line := range strings.Split(strings.TrimSpace(logOut), "\n") {
				if line = strings.TrimSpace(line); line != "" {
					dctx.recentCommits = append(dctx.recentCommits, line)
				}
			}
		}
	}

	var preferredProvider protocol.Provider
	var preferredModel string
	if p.SessionID != "" {
		if ss, err := e.store.GetSession(p.SessionID); err == nil && ss.WorkspaceID == p.WorkspaceID {
			preferredProvider = ss.Provider
			preferredModel = ss.Model
		}
	}

	prompt := buildCommitDraftPrompt(dctx)
	var drafted string
	ok := e.runIsolatedDraftTurn(ctx, dir, preferredProvider, preferredModel, false, "commit-draft", prompt, commitDraftMaxTTL, func(raw string) bool {
		cleaned := sanitizeCommitMessage(raw)
		if cleaned == "" {
			return false
		}
		drafted = cleaned
		return true
	})
	if ctx.Err() != nil {
		return r, ctx.Err()
	}
	if !ok {
		return r, panelError("无法通过 AI 生成提交信息，请检查 Agent 配置后重试或手动输入")
	}
	r.CommitMessage = drafted
	r.DraftSource = "ai"
	return r, nil
}

func buildCommitDraftPrompt(dctx commitDraftContext) string {
	var b strings.Builder
	if dctx.language == "en" {
		b.WriteString("Write a concise Git commit message based strictly on the repository diff and recent commit style below. Do not run tools, do not read extra files, and do not modify anything. Output ONLY the plain commit message text (no markdown code fences, no quotes, no commentary). Keep the subject line under 72 characters.\n\n")
	} else {
		b.WriteString("请严格根据以下仓库差异与近期提交风格生成一条简洁准确的 Git 提交信息。不要调用任何工具或修改文件。只输出纯文本提交信息本身（不要包含 Markdown 代码块、引号或额外解释）。首行主题保持在 72 个字符以内。\n\n")
	}
	if dctx.staged {
		b.WriteString("Scope: staged changes\n")
	} else {
		b.WriteString("Scope: working tree changes\n")
	}
	if len(dctx.recentCommits) > 0 {
		b.WriteString("Recent commit subjects:\n")
		for _, c := range dctx.recentCommits {
			fmt.Fprintf(&b, "- %s\n", c)
		}
		b.WriteByte('\n')
	}
	if len(dctx.untracked) > 0 {
		b.WriteString("New untracked files:\n")
		limit := min(25, len(dctx.untracked))
		for _, f := range dctx.untracked[:limit] {
			fmt.Fprintf(&b, "- %s\n", f)
		}
		b.WriteByte('\n')
	}
	if dctx.statSummary != "" {
		b.WriteString("Diff stat:\n")
		b.WriteString(dctx.statSummary)
		b.WriteString("\n\n")
	}
	if dctx.diffText != "" {
		b.WriteString("Diff:\n")
		b.WriteString(dctx.diffText)
		b.WriteByte('\n')
	}
	return b.String()
}

func sanitizeCommitMessage(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
		s = strings.TrimSpace(s)
	}
	s = strings.Trim(s, "`")
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	if len(s) > 2048 {
		s = truncateUTF8(s, 2048)
	}
	return strings.TrimSpace(s)
}
