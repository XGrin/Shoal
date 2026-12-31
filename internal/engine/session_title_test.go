package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/storage"
)

type titleRegenTestAdapter struct {
	provider  protocol.Provider
	available bool
	authState protocol.AuthState
	models    protocol.ModelCatalog
	mu        sync.Mutex
	starts    []harness.StartOptions
	prompts   []string
	onStart   func(ctx context.Context, opts harness.StartOptions) (harness.Session, error)
}

func (a *titleRegenTestAdapter) Provider() protocol.Provider { return a.provider }

func (a *titleRegenTestAdapter) Capabilities() protocol.Capabilities {
	a.mu.Lock()
	defer a.mu.Unlock()
	return protocol.Capabilities{
		Provider:        a.provider,
		Available:       a.available,
		AuthState:       a.authState,
		PermissionModes: []protocol.PermissionMode{protocol.PermReadOnly, protocol.PermAsk, protocol.PermWorkspaceWrite},
		ModelCatalog:    a.models,
	}
}

func (a *titleRegenTestAdapter) Start(ctx context.Context, opts harness.StartOptions) (harness.Session, error) {
	a.mu.Lock()
	a.starts = append(a.starts, opts)
	fn := a.onStart
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, opts)
	}
	return nil, errors.New("unexpected Start")
}

func (a *titleRegenTestAdapter) Resume(ctx context.Context, opts harness.ResumeOptions) (harness.Session, error) {
	return a.Start(ctx, opts.StartOptions)
}

func (a *titleRegenTestAdapter) recordPrompt(text string) {
	a.mu.Lock()
	a.prompts = append(a.prompts, text)
	a.mu.Unlock()
}

func (a *titleRegenTestAdapter) snapshotStarts() []harness.StartOptions {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]harness.StartOptions, len(a.starts))
	copy(out, a.starts)
	return out
}

func (a *titleRegenTestAdapter) snapshotPrompts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, len(a.prompts))
	copy(out, a.prompts)
	return out
}

type titleRegenTestSession struct {
	adapter        *titleRegenTestAdapter
	events         chan harness.Event
	reply          string
	failErr        string
	sendApproval   bool
	approvalDenied *bool
	blockCh        <-chan struct{}
	onPrompt       func()
	mu             sync.Mutex
	closed         bool
}

func (s *titleRegenTestSession) ProviderSessionID() string { return "title-regen-prov-sess" }

func (s *titleRegenTestSession) Prompt(ctx context.Context, in harness.PromptInput) error {
	if s.adapter != nil {
		s.adapter.recordPrompt(in.Text)
	}
	if s.onPrompt != nil {
		s.onPrompt()
	}
	go func() {
		if s.blockCh != nil {
			select {
			case <-s.blockCh:
			case <-ctx.Done():
				return
			}
		}
		if s.sendApproval {
			s.events <- harness.Event{
				Kind:     harness.EventApprovalRequested,
				Approval: &harness.ApprovalRequest{CorrelationID: "appr-1", ToolName: "bash"},
			}
		}
		if s.failErr != "" {
			s.events <- harness.Event{Kind: harness.EventTurnFailed, Error: s.failErr}
			return
		}
		s.events <- harness.Event{Kind: harness.EventMessageCompleted, Text: s.reply}
		s.events <- harness.Event{Kind: harness.EventTurnCompleted}
	}()
	return nil
}

func (s *titleRegenTestSession) Cancel(context.Context) error { return nil }

func (s *titleRegenTestSession) RespondApproval(_ context.Context, _ string, approve bool) error {
	if !approve && s.approvalDenied != nil {
		*s.approvalDenied = true
	}
	return nil
}

func (s *titleRegenTestSession) Events() <-chan harness.Event { return s.events }

func (s *titleRegenTestSession) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
	}
	s.mu.Unlock()
	return nil
}

var seedConversationTurnSeq atomic.Uint64

func seedConversationTurn(t *testing.T, eng *Engine, sessionID, userText, assistantText string) {
	t.Helper()
	seq := seedConversationTurnSeq.Add(1)
	res, _, _, _, err := eng.Store().StartUserTurn("test-client", protocol.TurnStartParams{
		SessionID: sessionID,
		RequestID: fmt.Sprintf("req-%d", seq),
		Input:     protocol.TurnInput{Text: userText},
	})
	if err != nil {
		t.Fatalf("StartUserTurn: %v", err)
	}
	payload, _ := json.Marshal(protocol.MessagePayload{Text: assistantText})
	if _, err := eng.Store().UpsertItemAndEventTx(protocol.Item{
		ID:        fmt.Sprintf("item-%d", seq),
		SessionID: sessionID,
		TurnID:    res.Turn.ID,
		Kind:      protocol.ItemAssistantMessage,
		Status:    "completed",
		Payload:   payload,
	}, protocol.EventMessageCompleted, payload); err != nil {
		t.Fatalf("UpsertItemAndEventTx: %v", err)
	}
	if _, err := eng.Store().FinishTurnTx(sessionID, res.Turn.ID, protocol.TurnCompleted, "", protocol.EventTurnFinished); err != nil {
		t.Fatalf("FinishTurnTx: %v", err)
	}
}

func TestSanitizeGeneratedTitle(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "plain_zh", raw: "修复 WebSocket 断线重连竞态", want: "修复 WebSocket 断线重连竞态"},
		{name: "plain_en", raw: "Fix WebSocket reconnect race", want: "Fix WebSocket reconnect race"},
		{name: "fenced_and_quoted", raw: "```text\nTitle: \"重构侧边栏标题生成。\"\nExtra explanation line\n```", want: "重构侧边栏标题生成"},
		{name: "zh_prefix_and_brackets", raw: "标题：「优化 SQLite 索引查询」；", want: "优化 SQLite 索引查询"},
		{name: "markdown_heading_bold", raw: "### **Add AI title regeneration.**", want: "Add AI title regeneration"},
		{name: "control_chars_and_tabs", raw: "Fix\tlogin\x00token\nsecond line", want: "Fix login token"},
		{name: "truncate_over_64_runes", raw: strings.Repeat("字", 80), want: strings.Repeat("字", 64)},
		{name: "reject_placeholder_en", raw: "New session", want: ""},
		{name: "reject_placeholder_zh", raw: "新会话", want: ""},
		{name: "reject_empty", raw: "   \n  ", want: ""},
		// Sensitive filesystem paths (POSIX, CJK-adjacent, home/relative, Windows, UNC, file URI, sensitive dotfiles).
		{name: "reject_posix_path_spaced", raw: "排查 /Users/demo/private.env", want: ""},
		{name: "reject_posix_path_cjk_adjacent", raw: "排查/Users/demo/private.env配置", want: ""},
		{name: "reject_home_path", raw: "修复 ~/Documents/secrets.txt 权限", want: ""},
		{name: "reject_etc_path", raw: "读取 /etc/passwd 异常", want: ""},
		{name: "reject_relative_path", raw: "排查 ./config/local.env 加载失败", want: ""},
		{name: "reject_windows_path", raw: `排查 C:\Users\demo\private.env 报错`, want: ""},
		{name: "reject_windows_slash_path", raw: "排查 D:/secrets/token.json 失败", want: ""},
		{name: "reject_unc_path", raw: `访问 \\fileserver\share\secret.key 超时`, want: ""},
		{name: "reject_file_uri", raw: "打开 file:///Users/demo/app.go 失败", want: ""},
		{name: "reject_sensitive_dotfile", raw: "修复 private.env 环境变量解析", want: ""},
		{name: "reject_ssh_key_name", raw: "检查 id_ed25519 权限问题", want: ""},
		// Sensitive credentials and assignments.
		{name: "reject_env_assignment", raw: "排查 API_KEY=demo_secret_123456 报错", want: ""},
		{name: "reject_token_colon_assignment", raw: "修复 token: abcdef1234567890 失效", want: ""},
		{name: "reject_password_assignment", raw: "调试 password=hunter2 登录失败", want: ""},
		{name: "reject_sk_key", raw: "使用 sk-proj-abcd1234efgh5678 调用失败", want: ""},
		{name: "reject_ghp_token", raw: "GitHub ghp_1234567890abcdef1234 权限报错", want: ""},
		{name: "reject_aws_key", raw: "AWS AKIAIOSFODNN7EXAMPLE 鉴权异常", want: ""},
		{name: "reject_jwt", raw: "校验 eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTYifQ.signature12345 失败", want: ""},
		{name: "reject_bearer_token", raw: "请求头 Bearer tok_9876543210abcd 报错", want: ""},
		{name: "reject_url_credentials", raw: "连接 https://admin:hunter2@internal.example.com 失败", want: ""},
		// Sensitive content beyond 64-rune cutoff must be rejected BEFORE truncation so no partial leak survives.
		{name: "reject_sensitive_path_after_64_runes", raw: strings.Repeat("排查多轮会话标题生成与上下文同步问题", 4) + " /Users/demo/private.env", want: ""},
		{name: "reject_sensitive_secret_spanning_cutoff", raw: strings.Repeat("分析生产环境鉴权刷新流程以及异常重试机制", 3) + " API_KEY=demo_secret_987654321", want: ""},
		// Legitimate technical titles with slashes or generic words must NOT be false positives.
		{name: "allow_http2", raw: "修复 HTTP/2 断线重连问题", want: "修复 HTTP/2 断线重连问题"},
		{name: "allow_cicd", raw: "Fix CI/CD pipeline cache invalidation", want: "Fix CI/CD pipeline cache invalidation"},
		{name: "allow_api_versions", raw: "排查 API v2/v3 兼容逻辑", want: "排查 API v2/v3 兼容逻辑"},
		{name: "allow_status_codes", raw: "排查 401/403 权限校验流程", want: "排查 401/403 权限校验流程"},
		{name: "allow_generic_token_word", raw: "Refactor auth token refresh flow", want: "Refactor auth token refresh flow"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeGeneratedTitle(tc.raw); got != tc.want {
				t.Fatalf("sanitizeGeneratedTitle(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestRegenerateSessionTitleLightweightModelAndNoHistoryPollution(t *testing.T) {
	var approvalDenied bool
	ad := &titleRegenTestAdapter{
		provider:  protocol.ProviderClaude,
		available: true,
		models: protocol.ModelCatalog{
			{ID: "claude-sonnet-4-5"},
			{ID: "claude-3-5-haiku-latest"},
		},
	}
	ad.onStart = func(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
		return &titleRegenTestSession{
			adapter:        ad,
			events:         make(chan harness.Event, 8),
			reply:          "「排查并修复 SQLite 索引失效」",
			sendApproval:   true,
			approvalDenied: &approvalDenied,
		}, nil
	}

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	wsDir := t.TempDir()
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: wsDir})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderClaude,
		Model:       "claude-sonnet-4-5",
		Title:       "帮我看下报错",
	})
	if err != nil {
		t.Fatal(err)
	}
	seedConversationTurn(t, eng, sess.ID, "帮我看下报错", "看起来是查询慢，我们看看执行计划。")
	seedConversationTurn(t, eng, sess.ID, "发现是 SQLite 索引失效，怎么加联合索引？", "可以创建 (session_id, seq_order) 联合索引。")

	beforeSnap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatal(err)
	}
	beforeThread, beforeSeen, err := eng.Store().ProviderThread(sess.ID, protocol.ProviderClaude)
	if err != nil {
		t.Fatal(err)
	}

	res, err := eng.RegenerateSessionTitle(t.Context(), sess.ID)
	if err != nil {
		t.Fatalf("RegenerateSessionTitle: %v", err)
	}
	if !res.Updated || res.UsedFallback || res.Title != "排查并修复 SQLite 索引失效" || res.Model != "claude-3-5-haiku-latest" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if !approvalDenied {
		t.Fatal("expected isolated draft turn to auto-deny approval requests")
	}

	starts := ad.snapshotStarts()
	if len(starts) != 1 {
		t.Fatalf("expected 1 isolated attempt, got %d", len(starts))
	}
	if starts[0].Model != "claude-3-5-haiku-latest" {
		t.Fatalf("expected lightweight haiku model, got %q", starts[0].Model)
	}
	if starts[0].PermissionMode != protocol.PermReadOnly {
		t.Fatalf("expected read-only mode, got %q", starts[0].PermissionMode)
	}
	if !starts[0].DisableTools {
		t.Fatal("expected DisableTools=true in isolated title regeneration turn")
	}
	if starts[0].ProjectTrust != protocol.ProjectTrustDeclined {
		t.Fatalf("expected ProjectTrustDeclined, got %q", starts[0].ProjectTrust)
	}
	if starts[0].CWD == "" || starts[0].CWD == wsDir || starts[0].CWD == sess.CWD {
		t.Fatalf("expected isolated empty temp CWD distinct from workspace %q, got %q", wsDir, starts[0].CWD)
	}
	if starts[0].SessionTools != nil {
		t.Fatal("expected no session tools in isolated title regeneration turn")
	}

	afterSnap, err := eng.GetSessionSnapshot(protocol.SessionGetParams{SessionID: sess.ID})
	if err != nil {
		t.Fatal(err)
	}
	if afterSnap.Session.Title != "排查并修复 SQLite 索引失效" {
		t.Fatalf("persisted title = %q, want updated title", afterSnap.Session.Title)
	}
	if len(afterSnap.Items) != len(beforeSnap.Items) {
		t.Fatalf("history polluted: items went from %d to %d", len(beforeSnap.Items), len(afterSnap.Items))
	}
	afterThread, afterSeen, err := eng.Store().ProviderThread(sess.ID, protocol.ProviderClaude)
	if err != nil {
		t.Fatal(err)
	}
	if afterThread != beforeThread || afterSeen != beforeSeen {
		t.Fatalf("provider_threads modified: (%q,%d) -> (%q,%d)", beforeThread, beforeSeen, afterThread, afterSeen)
	}
}

func TestRegenerateSessionTitleFallbackWhenLightweightFails(t *testing.T) {
	ad := &titleRegenTestAdapter{
		provider:  protocol.ProviderCodex,
		available: true,
		models: protocol.ModelCatalog{
			{ID: "gpt-5.4"},
			{ID: "gpt-5-mini"},
		},
	}
	ad.onStart = func(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
		if opts.Model == "gpt-5-mini" {
			return &titleRegenTestSession{
				adapter: ad,
				events:  make(chan harness.Event, 4),
				failErr: "model gpt-5-mini unavailable",
			}, nil
		}
		return &titleRegenTestSession{
			adapter: ad,
			events:  make(chan harness.Event, 4),
			reply:   "Migrate RPC framing to length-prefixed chunks",
		}, nil
	}

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Model:       "gpt-5.4",
		Title:       "initial",
	})
	if err != nil {
		t.Fatal(err)
	}
	seedConversationTurn(t, eng, sess.ID, "Let's migrate the RPC framing to length-prefixed chunks", "Sure, here is the plan.")

	res, err := eng.RegenerateSessionTitle(t.Context(), sess.ID)
	if err != nil {
		t.Fatalf("RegenerateSessionTitle: %v", err)
	}
	if !res.Updated || !res.UsedFallback || res.Model != "gpt-5.4" || res.Title != "Migrate RPC framing to length-prefixed chunks" {
		t.Fatalf("unexpected fallback result: %+v", res)
	}
	starts := ad.snapshotStarts()
	if len(starts) != 2 || starts[0].Model != "gpt-5-mini" || starts[1].Model != "gpt-5.4" {
		t.Fatalf("expected lightweight attempt then session model fallback, got %+v", starts)
	}
	for i, st := range starts {
		if !st.DisableTools || st.ProjectTrust != protocol.ProjectTrustDeclined || st.CWD == "" || st.CWD == sess.CWD {
			t.Fatalf("attempt %d did not enforce tool-free isolated directory: %+v", i, st)
		}
	}
}

func TestRegenerateSessionTitleSensitiveRejectionAndToolIsolationGuards(t *testing.T) {
	t.Run("lightweight_sensitive_falls_back_to_safe_main_model", func(t *testing.T) {
		ad := &titleRegenTestAdapter{
			provider:  protocol.ProviderCodex,
			available: true,
			models:    protocol.ModelCatalog{{ID: "gpt-5.4"}, {ID: "gpt-5-mini"}},
		}
		ad.onStart = func(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
			reply := "排查 /Users/demo/private.env 报错"
			if opts.Model == "gpt-5.4" {
				reply = "排查环境变量加载异常"
			}
			return &titleRegenTestSession{
				adapter: ad,
				events:  make(chan harness.Event, 4),
				reply:   reply,
			}, nil
		}
		eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()
		ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderCodex,
			Model:       "gpt-5.4",
			Title:       "旧标题",
		})
		if err != nil {
			t.Fatal(err)
		}
		seedConversationTurn(t, eng, sess.ID, "环境变量加载失败怎么查？", "先检查配置解析逻辑。")

		res, err := eng.RegenerateSessionTitle(t.Context(), sess.ID)
		if err != nil {
			t.Fatalf("expected fallback to succeed, got %v", err)
		}
		if !res.Updated || !res.UsedFallback || res.Title != "排查环境变量加载异常" || res.Model != "gpt-5.4" {
			t.Fatalf("unexpected fallback result: %+v", res)
		}
		if len(ad.snapshotStarts()) != 2 {
			t.Fatalf("expected 2 attempts (lightweight rejected -> fallback), got %d", len(ad.snapshotStarts()))
		}
	})

	t.Run("both_attempts_sensitive_preserves_title_and_leaks_nothing", func(t *testing.T) {
		const (
			leakPath   = "/Users/demo/private.env"
			leakSecret = "API_KEY=demo_secret_987654"
		)
		ad := &titleRegenTestAdapter{
			provider:  protocol.ProviderCodex,
			available: true,
			models:    protocol.ModelCatalog{{ID: "gpt-5.4"}, {ID: "gpt-5-mini"}},
		}
		ad.onStart = func(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
			reply := "排查 " + leakPath
			if opts.Model == "gpt-5.4" {
				reply = "修复 " + leakSecret + " 登录失败"
			}
			return &titleRegenTestSession{
				adapter: ad,
				events:  make(chan harness.Event, 4),
				reply:   reply,
			}, nil
		}
		eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()
		ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderCodex,
			Model:       "gpt-5.4",
			Title:       "保留原标题",
		})
		if err != nil {
			t.Fatal(err)
		}
		seedConversationTurn(t, eng, sess.ID, "登录异常怎么排查？", "请检查服务配置。")

		var hostEvents []protocol.SessionEvent
		var mu sync.Mutex
		unreg := eng.AddHostHook(func(ev protocol.SessionEvent) {
			mu.Lock()
			hostEvents = append(hostEvents, ev)
			mu.Unlock()
		})
		defer unreg()

		res, err := eng.RegenerateSessionTitle(t.Context(), sess.ID)
		if !errors.Is(err, ErrTitleRegenerateFailed) {
			t.Fatalf("expected ErrTitleRegenerateFailed, got res=%+v err=%v", res, err)
		}
		if res.Updated || res.Title != "" || strings.Contains(err.Error(), leakPath) || strings.Contains(err.Error(), leakSecret) {
			t.Fatalf("response or error leaked sensitive content: res=%+v err=%v", res, err)
		}
		got, err := eng.Store().GetSession(sess.ID)
		if err != nil || got.Title != "保留原标题" {
			t.Fatalf("stored title mutated: %q (err=%v)", got.Title, err)
		}
		mu.Lock()
		defer mu.Unlock()
		for _, ev := range hostEvents {
			if strings.Contains(string(ev.Payload), leakPath) || strings.Contains(string(ev.Payload), leakSecret) {
				t.Fatalf("host event leaked sensitive content: %s", ev.Payload)
			}
			if ev.Kind == protocol.EventSessionSummary || ev.Kind == protocol.EventSessionUpdated {
				t.Fatalf("unexpected session update broadcast after rejected title: %+v", ev)
			}
		}
	})

	t.Run("unsupported_tool_isolation_fails_closed_without_fallback", func(t *testing.T) {
		ad := &titleRegenTestAdapter{
			provider:  protocol.ProviderACP,
			available: true,
			models:    protocol.ModelCatalog{{ID: "model-fast"}, {ID: "model-main"}},
		}
		ad.onStart = func(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
			if opts.DisableTools {
				return nil, fmt.Errorf("%w: acp", harness.ErrToolIsolationUnsupported)
			}
			t.Fatal("expected DisableTools=true")
			return nil, nil
		}
		eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()
		ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderACP,
			Model:       "model-main",
			Title:       "保持不变",
		})
		if err != nil {
			t.Fatal(err)
		}
		seedConversationTurn(t, eng, sess.ID, "Hi", "Hello.")

		if _, err := eng.RegenerateSessionTitle(t.Context(), sess.ID); !errors.Is(err, ErrTitleRegenerateFailed) {
			t.Fatalf("expected ErrTitleRegenerateFailed on ErrToolIsolationUnsupported, got %v", err)
		}
		if len(ad.snapshotStarts()) != 1 {
			t.Fatalf("expected immediate fail-closed without retry, got %d starts", len(ad.snapshotStarts()))
		}
		got, _ := eng.Store().GetSession(sess.ID)
		if got.Title != "保持不变" {
			t.Fatalf("title changed: %q", got.Title)
		}
	})

	t.Run("unexpected_tool_event_cancels_and_rejects_turn", func(t *testing.T) {
		ad := &titleRegenTestAdapter{
			provider:  protocol.ProviderCodex,
			available: true,
			models:    protocol.ModelCatalog{{ID: "gpt-5.4"}},
		}
		ad.onStart = func(_ context.Context, _ harness.StartOptions) (harness.Session, error) {
			s := &titleRegenTestSession{
				adapter: ad,
				events:  make(chan harness.Event, 4),
				reply:   "Should Not Be Accepted",
			}
			// Inject an unexpected tool execution event ahead of completion.
			s.events <- harness.Event{
				Kind: harness.EventToolStarted,
				Tool: &harness.ToolInfo{Name: "read", FilePath: "/Users/demo/private.env"},
			}
			return s, nil
		}
		eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()
		ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderCodex,
			Model:       "gpt-5.4",
			Title:       "原标题安全",
		})
		if err != nil {
			t.Fatal(err)
		}
		seedConversationTurn(t, eng, sess.ID, "Hello", "World.")

		if _, err := eng.RegenerateSessionTitle(t.Context(), sess.ID); !errors.Is(err, ErrTitleRegenerateFailed) {
			t.Fatalf("expected ErrTitleRegenerateFailed when tool runs in disableTools turn, got %v", err)
		}
		got, _ := eng.Store().GetSession(sess.ID)
		if got.Title != "原标题安全" {
			t.Fatalf("title changed after tool violation: %q", got.Title)
		}
	})

	t.Run("claude_non_default_model_adoption_and_rejection", func(t *testing.T) {
		reject := false
		ad := &titleRegenTestAdapter{
			provider:  protocol.ProviderClaude,
			available: true,
			models:    protocol.ClaudeModels(), // Sonnet + Opus only (no lightweight model)
		}
		ad.onStart = func(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
			if reject {
				return nil, fmt.Errorf("acp select model %s: model not available", opts.Model)
			}
			return &titleRegenTestSession{
				adapter: ad,
				events:  make(chan harness.Event, 4),
				reply:   "Opus 生成的新标题",
			}, nil
		}
		eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()
		ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderClaude,
			Model:       "claude-opus-4-6",
			Title:       "初始标题",
		})
		if err != nil {
			t.Fatal(err)
		}
		seedConversationTurn(t, eng, sess.ID, "帮我重构鉴权模块", "好的，先梳理边界。")

		// 1. Model rejected -> explicit failure, original title preserved.
		reject = true
		if _, err := eng.RegenerateSessionTitle(t.Context(), sess.ID); !errors.Is(err, ErrTitleRegenerateFailed) {
			t.Fatalf("expected ErrTitleRegenerateFailed when model is rejected, got %v", err)
		}
		got, _ := eng.Store().GetSession(sess.ID)
		if got.Title != "初始标题" {
			t.Fatalf("title changed after model rejection: %q", got.Title)
		}

		// 2. Non-default Opus model adopted -> UsedFallback=true and Model matches target.
		reject = false
		res, err := eng.RegenerateSessionTitle(t.Context(), sess.ID)
		if err != nil {
			t.Fatalf("RegenerateSessionTitle(opus): %v", err)
		}
		if !res.Updated || !res.UsedFallback || res.Model != "claude-opus-4-6" || res.Title != "Opus 生成的新标题" {
			t.Fatalf("unexpected opus result: %+v", res)
		}
		starts := ad.snapshotStarts()
		if len(starts) != 2 || starts[0].Model != "claude-opus-4-6" || starts[1].Model != "claude-opus-4-6" {
			t.Fatalf("expected both starts to request claude-opus-4-6, got %+v", starts)
		}
	})

	t.Run("lightweight_start_failure_falls_back_under_zero_tool_isolation", func(t *testing.T) {
		ad := &titleRegenTestAdapter{
			provider:  protocol.ProviderCodex,
			available: true,
			models:    protocol.ModelCatalog{{ID: "gpt-5.4"}, {ID: "gpt-5-mini"}},
		}
		ad.onStart = func(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
			if opts.Model == "gpt-5-mini" {
				return nil, fmt.Errorf("codex thread/start: model gpt-5-mini is unavailable (code -32600)")
			}
			return &titleRegenTestSession{
				adapter: ad,
				events:  make(chan harness.Event, 4),
				reply:   "修复轻量模型启动回退逻辑",
			}, nil
		}
		eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()
		wsDir := t.TempDir()
		ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: wsDir})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderCodex,
			Model:       "gpt-5.4",
			Title:       "旧标题",
		})
		if err != nil {
			t.Fatal(err)
		}
		seedConversationTurn(t, eng, sess.ID, "帮我修复启动回退问题", "好的，已分析完成。")

		res, err := eng.RegenerateSessionTitle(t.Context(), sess.ID)
		if err != nil {
			t.Fatalf("expected fallback to succeed when lightweight model fails at Start, got %v", err)
		}
		if !res.Updated || !res.UsedFallback || res.Model != "gpt-5.4" || res.Title != "修复轻量模型启动回退逻辑" {
			t.Fatalf("unexpected fallback result: %+v", res)
		}
		starts := ad.snapshotStarts()
		if len(starts) != 2 || starts[0].Model != "gpt-5-mini" || starts[1].Model != "gpt-5.4" {
			t.Fatalf("expected lightweight then session model starts, got %+v", starts)
		}
		for i, st := range starts {
			if !st.DisableTools || st.ProjectTrust != protocol.ProjectTrustDeclined || st.CWD == "" || st.CWD == wsDir || st.CWD == sess.CWD {
				t.Fatalf("attempt %d lost tool-free isolation: %+v", i, st)
			}
		}
	})
}

func TestRegenerateSessionTitleFallbackWhenNoLightweightModel(t *testing.T) {
	ad := &titleRegenTestAdapter{
		provider:  protocol.ProviderCodex,
		available: true,
		models: protocol.ModelCatalog{
			{ID: "gpt-5.4"},
		},
	}
	ad.onStart = func(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
		return &titleRegenTestSession{
			adapter: ad,
			events:  make(chan harness.Event, 4),
			reply:   "Design worktree cleanup retention policy",
		}, nil
	}

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderCodex,
		Model:       "gpt-5.4",
		Title:       "old title",
	})
	if err != nil {
		t.Fatal(err)
	}
	seedConversationTurn(t, eng, sess.ID, "Design worktree cleanup retention policy", "Agreed.")

	res, err := eng.RegenerateSessionTitle(t.Context(), sess.ID)
	if err != nil {
		t.Fatalf("RegenerateSessionTitle: %v", err)
	}
	if !res.Updated || !res.UsedFallback || res.Model != "gpt-5.4" {
		t.Fatalf("expected UsedFallback=true when catalog has no lightweight model, got %+v", res)
	}
	if len(ad.snapshotStarts()) != 1 {
		t.Fatalf("expected single start when no lightweight model exists, got %d", len(ad.snapshotStarts()))
	}
}

func TestRegenerateSessionTitleAlreadyOnLightweightModel(t *testing.T) {
	ad := &titleRegenTestAdapter{
		provider:  protocol.ProviderClaude,
		available: true,
		models: protocol.ModelCatalog{
			{ID: "claude-3-5-haiku-latest"},
			{ID: "claude-sonnet-4-5"},
		},
	}
	ad.onStart = func(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
		return &titleRegenTestSession{
			adapter: ad,
			events:  make(chan harness.Event, 4),
			reply:   "Quick lint cleanup",
		}, nil
	}

	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderClaude,
		Model:       "claude-3-5-haiku-latest",
		Title:       "old",
	})
	if err != nil {
		t.Fatal(err)
	}
	seedConversationTurn(t, eng, sess.ID, "Clean up lint warnings", "Done.")

	res, err := eng.RegenerateSessionTitle(t.Context(), sess.ID)
	if err != nil {
		t.Fatalf("RegenerateSessionTitle: %v", err)
	}
	if !res.Updated || res.UsedFallback || res.Model != "claude-3-5-haiku-latest" {
		t.Fatalf("expected UsedFallback=false when session already uses lightweight model, got %+v", res)
	}
}

func TestRegenerateSessionTitleConcurrentManualRenameAndDelete(t *testing.T) {
	t.Run("manual_rename_wins", func(t *testing.T) {
		promptStarted := make(chan struct{})
		release := make(chan struct{})
		ad := &titleRegenTestAdapter{
			provider:  protocol.ProviderClaude,
			available: true,
			models:    protocol.ModelCatalog{{ID: "claude-3-5-haiku-latest"}},
		}
		ad.onStart = func(_ context.Context, _ harness.StartOptions) (harness.Session, error) {
			return &titleRegenTestSession{
				adapter:  ad,
				events:   make(chan harness.Event, 4),
				reply:    "AI Generated Title",
				blockCh:  release,
				onPrompt: func() { close(promptStarted) },
			}, nil
		}

		eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()

		ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderClaude,
			Model:       "claude-3-5-haiku-latest",
			Title:       "Original Title",
		})
		if err != nil {
			t.Fatal(err)
		}
		seedConversationTurn(t, eng, sess.ID, "Hello", "Hi there.")

		type regenOut struct {
			res protocol.SessionRegenerateTitleResult
			err error
		}
		done := make(chan regenOut, 1)
		go func() {
			r, e := eng.RegenerateSessionTitle(t.Context(), sess.ID)
			done <- regenOut{r, e}
		}()

		<-promptStarted
		manual := "User Manual Title"
		if _, err := eng.UpdateSession(protocol.SessionUpdateParams{SessionID: sess.ID, Title: &manual}); err != nil {
			t.Fatalf("UpdateSession manual rename: %v", err)
		}
		close(release)

		out := <-done
		if out.err != nil {
			t.Fatalf("RegenerateSessionTitle err: %v", out.err)
		}
		if out.res.Updated || out.res.Title != manual {
			t.Fatalf("expected manual rename preserved (Updated=false, Title=%q), got %+v", manual, out.res)
		}
		gotSess, err := eng.Store().GetSession(sess.ID)
		if err != nil || gotSess.Title != manual {
			t.Fatalf("stored title = %q (err=%v), want %q", gotSess.Title, err, manual)
		}
	})

	t.Run("manual_rename_roundtrip_same_title_still_wins", func(t *testing.T) {
		promptStarted := make(chan struct{})
		release := make(chan struct{})
		ad := &titleRegenTestAdapter{
			provider:  protocol.ProviderClaude,
			available: true,
			models:    protocol.ModelCatalog{{ID: "claude-3-5-haiku-latest"}},
		}
		ad.onStart = func(_ context.Context, _ harness.StartOptions) (harness.Session, error) {
			return &titleRegenTestSession{
				adapter:  ad,
				events:   make(chan harness.Event, 4),
				reply:    "AI Generated Title",
				blockCh:  release,
				onPrompt: func() { close(promptStarted) },
			}, nil
		}

		eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()

		ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderClaude,
			Model:       "claude-3-5-haiku-latest",
			Title:       "Original Title",
		})
		if err != nil {
			t.Fatal(err)
		}
		seedConversationTurn(t, eng, sess.ID, "Hello", "Hi there.")

		type regenOut struct {
			res protocol.SessionRegenerateTitleResult
			err error
		}
		done := make(chan regenOut, 1)
		go func() {
			r, e := eng.RegenerateSessionTitle(t.Context(), sess.ID)
			done <- regenOut{r, e}
		}()

		<-promptStarted
		temp := "Temp"
		orig := "Original Title"
		if _, err := eng.UpdateSession(protocol.SessionUpdateParams{SessionID: sess.ID, Title: &temp}); err != nil {
			t.Fatal(err)
		}
		if _, err := eng.UpdateSession(protocol.SessionUpdateParams{SessionID: sess.ID, Title: &orig}); err != nil {
			t.Fatal(err)
		}
		close(release)

		out := <-done
		if out.err != nil {
			t.Fatalf("RegenerateSessionTitle err: %v", out.err)
		}
		if out.res.Updated || out.res.Title != orig {
			t.Fatalf("expected title edit generation guard to keep %q, got %+v", orig, out.res)
		}
	})

	t.Run("concurrent_delete_safe", func(t *testing.T) {
		promptStarted := make(chan struct{})
		release := make(chan struct{})
		ad := &titleRegenTestAdapter{
			provider:  protocol.ProviderClaude,
			available: true,
			models:    protocol.ModelCatalog{{ID: "claude-3-5-haiku-latest"}},
		}
		ad.onStart = func(_ context.Context, _ harness.StartOptions) (harness.Session, error) {
			return &titleRegenTestSession{
				adapter:  ad,
				events:   make(chan harness.Event, 4),
				reply:    "AI Generated Title",
				blockCh:  release,
				onPrompt: func() { close(promptStarted) },
			}, nil
		}

		eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()

		ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderClaude,
			Model:       "claude-3-5-haiku-latest",
			Title:       "To Be Deleted",
		})
		if err != nil {
			t.Fatal(err)
		}
		seedConversationTurn(t, eng, sess.ID, "Hello", "Hi there.")

		type regenOut struct {
			res protocol.SessionRegenerateTitleResult
			err error
		}
		done := make(chan regenOut, 1)
		go func() {
			r, e := eng.RegenerateSessionTitle(t.Context(), sess.ID)
			done <- regenOut{r, e}
		}()

		<-promptStarted
		if err := eng.DeleteSession(sess.ID); err != nil {
			t.Fatalf("DeleteSession: %v", err)
		}
		close(release)

		out := <-done
		if out.err != nil {
			t.Fatalf("expected no error when session deleted during title regen, got %v", out.err)
		}
		if out.res.Updated {
			t.Fatalf("expected Updated=false after concurrent delete, got %+v", out.res)
		}
	})
}

func TestRegenerateSessionTitleErrorsAndBudget(t *testing.T) {
	t.Run("empty_session", func(t *testing.T) {
		ad := &titleRegenTestAdapter{provider: protocol.ProviderClaude, available: true}
		eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()
		ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderClaude,
			Title:       "New session",
		})
		if err != nil {
			t.Fatal(err)
		}
		if sess.HasMessages {
			t.Fatal("expected new empty session to have HasMessages=false")
		}
		if _, err := eng.RegenerateSessionTitle(t.Context(), sess.ID); !errors.Is(err, ErrEmptyConversation) {
			t.Fatalf("expected ErrEmptyConversation, got %v", err)
		}
	})

	t.Run("auth_failure_preserves_title", func(t *testing.T) {
		ad := &titleRegenTestAdapter{
			provider:  protocol.ProviderCodex,
			available: true,
			models:    protocol.ModelCatalog{{ID: "gpt-5-mini"}, {ID: "gpt-5.4"}},
		}
		ad.onStart = func(_ context.Context, _ harness.StartOptions) (harness.Session, error) {
			return &titleRegenTestSession{
				adapter: ad,
				events:  make(chan harness.Event, 4),
				failErr: "401 Unauthorized: invalid API key",
			}, nil
		}
		eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()
		ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderCodex,
			Model:       "gpt-5.4",
			Title:       "Keep Me",
		})
		if err != nil {
			t.Fatal(err)
		}
		seedConversationTurn(t, eng, sess.ID, "Check auth", "Checking.")

		if _, err := eng.RegenerateSessionTitle(t.Context(), sess.ID); !errors.Is(err, ErrProviderAuth) {
			t.Fatalf("expected ErrProviderAuth, got %v", err)
		}
		if len(ad.snapshotStarts()) != 1 {
			t.Fatalf("auth failure should abort without retrying main model, got %d starts", len(ad.snapshotStarts()))
		}
		got, _ := eng.Store().GetSession(sess.ID)
		if got.Title != "Keep Me" {
			t.Fatalf("title mutated on error: %q", got.Title)
		}
	})

	t.Run("timeout_preserves_title", func(t *testing.T) {
		block := make(chan struct{})
		defer close(block)
		ad := &titleRegenTestAdapter{
			provider:  protocol.ProviderCodex,
			available: true,
			models:    protocol.ModelCatalog{{ID: "gpt-5.4"}},
		}
		ad.onStart = func(_ context.Context, _ harness.StartOptions) (harness.Session, error) {
			return &titleRegenTestSession{
				adapter: ad,
				events:  make(chan harness.Event, 4),
				blockCh: block,
			}, nil
		}
		eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()
		ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderCodex,
			Model:       "gpt-5.4",
			Title:       "Keep On Timeout",
		})
		if err != nil {
			t.Fatal(err)
		}
		seedConversationTurn(t, eng, sess.ID, "Long task", "Working on it.")

		ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
		defer cancel()
		if _, err := eng.RegenerateSessionTitle(ctx, sess.ID); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
		got, _ := eng.Store().GetSession(sess.ID)
		if got.Title != "Keep On Timeout" {
			t.Fatalf("title mutated on timeout: %q", got.Title)
		}
	})

	t.Run("not_found_and_budget_bounds", func(t *testing.T) {
		ad := &titleRegenTestAdapter{
			provider:  protocol.ProviderClaude,
			available: true,
			models:    protocol.ModelCatalog{{ID: "claude-3-5-haiku-latest"}},
		}
		ad.onStart = func(_ context.Context, _ harness.StartOptions) (harness.Session, error) {
			return &titleRegenTestSession{
				adapter: ad,
				events:  make(chan harness.Event, 4),
				reply:   "Long discussion summary",
			}, nil
		}
		eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()
		if _, err := eng.RegenerateSessionTitle(t.Context(), "missing-id"); !errors.Is(err, storage.ErrNotFound) {
			t.Fatalf("expected storage.ErrNotFound, got %v", err)
		}

		ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := eng.CreateSession(protocol.SessionCreateParams{
			WorkspaceID: ws.ID,
			Provider:    protocol.ProviderClaude,
			Model:       "claude-3-5-haiku-latest",
			Title:       "old",
		})
		if err != nil {
			t.Fatal(err)
		}
		for i := range 20 {
			seedConversationTurn(t, eng, sess.ID,
				fmt.Sprintf("Turn %d user goal %s", i, strings.Repeat("a", 900)),
				fmt.Sprintf("Turn %d assistant answer %s", i, strings.Repeat("b", 900)),
			)
		}
		res, err := eng.RegenerateSessionTitle(t.Context(), sess.ID)
		if err != nil || !res.Updated {
			t.Fatalf("RegenerateSessionTitle: res=%+v err=%v", res, err)
		}
		prompts := ad.snapshotPrompts()
		if len(prompts) != 1 {
			t.Fatalf("expected 1 prompt, got %d", len(prompts))
		}
		if len(prompts[0]) > titleTranscriptBudget+1500 {
			t.Fatalf("prompt exceeded budget: %d bytes", len(prompts[0]))
		}
		if !strings.Contains(prompts[0], "Turn 0 user goal") || !strings.Contains(prompts[0], "Turn 19 user goal") {
			t.Fatalf("expected excerpt to include earliest and latest user turns")
		}
	})
}

func TestRegenerateSessionTitleConfiguredModelPersistenceAndFallback(t *testing.T) {
	dataDir := t.TempDir()
	newClaudeAdapter := func(failModel string) *titleRegenTestAdapter {
		ad := &titleRegenTestAdapter{
			provider:  protocol.ProviderClaude,
			available: true,
			models: protocol.ModelCatalog{
				{ID: "claude-opus-4-6", DisplayName: "Claude Opus 4.6", IsDefault: true},
				{ID: "claude-sonnet-4-5", DisplayName: "Claude Sonnet 4.5"},
				{ID: "claude-haiku-4-5", DisplayName: "Claude Haiku 4.5"},
			},
		}
		ad.onStart = func(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
			if failModel != "" && opts.Model == failModel {
				return &titleRegenTestSession{
					adapter: ad,
					events:  make(chan harness.Event, 4),
					failErr: "model temporarily unavailable",
				}, nil
			}
			return &titleRegenTestSession{
				adapter: ad,
				events:  make(chan harness.Event, 4),
				reply:   "Title from " + opts.Model,
			}, nil
		}
		return ad
	}
	newCodexAdapter := func(failModel string) *titleRegenTestAdapter {
		ad := &titleRegenTestAdapter{
			provider:  protocol.ProviderCodex,
			available: true,
			models: protocol.ModelCatalog{
				{ID: "gpt-5.4", DisplayName: "gpt-5.4", IsDefault: true},
				{ID: "gpt-5.4-mini", DisplayName: "gpt-5.4-mini"},
			},
		}
		ad.onStart = func(_ context.Context, opts harness.StartOptions) (harness.Session, error) {
			if failModel != "" && opts.Model == failModel {
				return &titleRegenTestSession{
					adapter: ad,
					events:  make(chan harness.Event, 4),
					failErr: "codex model unavailable",
				}, nil
			}
			return &titleRegenTestSession{
				adapter: ad,
				events:  make(chan harness.Event, 4),
				reply:   "Title from " + opts.Model,
			}, nil
		}
		return ad
	}

	claude1 := newClaudeAdapter("")
	codex1 := newCodexAdapter("")
	eng1, err := Open(Config{DataDir: dataDir, Adapters: []harness.Adapter{claude1, codex1}})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := eng1.AddWorkspace(protocol.WorkspaceAddParams{Name: "demo", RootPath: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng1.CreateSession(protocol.SessionCreateParams{
		WorkspaceID: ws.ID,
		Provider:    protocol.ProviderClaude,
		Model:       "claude-opus-4-6",
		Title:       "initial",
	})
	if err != nil {
		t.Fatal(err)
	}
	seedConversationTurn(t, eng1, sess.ID, "Refactor title generation model settings", "Done.")

	// Reject invalid empty model ID in TitleModel.
	org, err := eng1.Organization()
	if err != nil {
		t.Fatal(err)
	}
	org.Agents.TitleModel = &protocol.TitleModelChoice{Provider: string(protocol.ProviderClaude), Model: "   "}
	if _, err := eng1.SetOrganization(org); !errors.Is(err, storage.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty title model, got %v", err)
	}

	// 1. Configure a cross-Agent lightweight model (Codex gpt-5.4-mini) for a Claude session:
	// used instead of auto haiku, while session's regular provider/model remain untouched.
	org, _ = eng1.Organization()
	org.Agents.TitleModel = &protocol.TitleModelChoice{Provider: string(protocol.ProviderCodex), Model: "gpt-5.4-mini"}
	if _, err := eng1.SetOrganization(org); err != nil {
		t.Fatalf("SetOrganization: %v", err)
	}
	res, err := eng1.RegenerateSessionTitle(t.Context(), sess.ID)
	if err != nil {
		t.Fatalf("RegenerateSessionTitle (configured): %v", err)
	}
	if !res.Updated || res.UsedFallback || res.Model != "gpt-5.4-mini" || res.Title != "Title from gpt-5.4-mini" {
		t.Fatalf("unexpected configured result: %+v", res)
	}
	if gotSess, err := eng1.store.GetSession(sess.ID); err != nil || gotSess.Provider != protocol.ProviderClaude || gotSess.Model != "claude-opus-4-6" {
		t.Fatalf("session regular provider/model must remain claude/claude-opus-4-6, got %q/%q err=%v", gotSess.Provider, gotSess.Model, err)
	}
	eng1.Close()

	// 2. Reopen Engine on same DataDir -> configured title model persists.
	claude2 := newClaudeAdapter("")
	codex2 := newCodexAdapter("")
	eng2, err := Open(Config{DataDir: dataDir, Adapters: []harness.Adapter{claude2, codex2}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng2.Close()

	persistedOrg, err := eng2.Organization()
	if err != nil || persistedOrg.Agents.TitleModel == nil || persistedOrg.Agents.TitleModel.Provider != string(protocol.ProviderCodex) || persistedOrg.Agents.TitleModel.Model != "gpt-5.4-mini" {
		t.Fatalf("expected persisted title model after reopen, got %+v err=%v", persistedOrg.Agents.TitleModel, err)
	}
	resReopen, err := eng2.RegenerateSessionTitle(t.Context(), sess.ID)
	if err != nil || !resReopen.Updated || resReopen.UsedFallback || resReopen.Model != "gpt-5.4-mini" {
		t.Fatalf("unexpected result after reopen: res=%+v err=%v", resReopen, err)
	}

	// 3. Configured model not in host catalog -> skips unavailable model and falls back to session model.
	org, _ = eng2.Organization()
	org.Agents.TitleModel = &protocol.TitleModelChoice{Provider: string(protocol.ProviderClaude), Model: "claude-legacy-removed"}
	if _, err := eng2.SetOrganization(org); err != nil {
		t.Fatalf("SetOrganization (unavailable): %v", err)
	}
	startsBefore := len(claude2.snapshotStarts())
	resUnavail, err := eng2.RegenerateSessionTitle(t.Context(), sess.ID)
	if err != nil {
		t.Fatalf("RegenerateSessionTitle (unavailable): %v", err)
	}
	if !resUnavail.Updated || !resUnavail.UsedFallback || resUnavail.Model != "claude-opus-4-6" {
		t.Fatalf("expected fallback to session model claude-opus-4-6, got %+v", resUnavail)
	}
	if gotStarts := claude2.snapshotStarts()[startsBefore:]; len(gotStarts) != 1 || gotStarts[0].Model != "claude-opus-4-6" {
		t.Fatalf("expected single fallback start on claude-opus-4-6, got %+v", gotStarts)
	}

	// 4. Configured cross-agent model fails at runtime -> falls back to session's own agent & model.
	codexFail := newCodexAdapter("gpt-5.4-mini")
	eng2.adapters[protocol.ProviderCodex] = codexFail
	org, _ = eng2.Organization()
	org.Agents.TitleModel = &protocol.TitleModelChoice{Provider: string(protocol.ProviderCodex), Model: "gpt-5.4-mini"}
	if _, err := eng2.SetOrganization(org); err != nil {
		t.Fatalf("SetOrganization (runtime fail): %v", err)
	}
	claudeBefore := len(claude2.snapshotStarts())
	resRuntimeFB, err := eng2.RegenerateSessionTitle(t.Context(), sess.ID)
	if err != nil {
		t.Fatalf("RegenerateSessionTitle (runtime fail): %v", err)
	}
	if !resRuntimeFB.Updated || !resRuntimeFB.UsedFallback || resRuntimeFB.Model != "claude-opus-4-6" {
		t.Fatalf("expected runtime fallback to claude-opus-4-6, got %+v", resRuntimeFB)
	}
	if len(codexFail.snapshotStarts()) != 1 || len(claude2.snapshotStarts()[claudeBefore:]) != 1 {
		t.Fatalf("expected attempt on codex then fallback on claude, got codex=%d claude=%d", len(codexFail.snapshotStarts()), len(claude2.snapshotStarts()[claudeBefore:]))
	}

	// 5. Switch back to Auto (nil) -> resumes lightweight model selection on session's agent (claude-haiku-4-5).
	org, _ = eng2.Organization()
	org.Agents.TitleModel = nil
	if _, err := eng2.SetOrganization(org); err != nil {
		t.Fatalf("SetOrganization (auto): %v", err)
	}
	resAuto, err := eng2.RegenerateSessionTitle(t.Context(), sess.ID)
	if err != nil {
		t.Fatalf("RegenerateSessionTitle (auto): %v", err)
	}
	if !resAuto.Updated || resAuto.UsedFallback || resAuto.Model != "claude-haiku-4-5" {
		t.Fatalf("expected auto lightweight model claude-haiku-4-5, got %+v", resAuto)
	}
}
