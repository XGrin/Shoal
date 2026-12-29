package ui

import (
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

func TestContextUsageBreakdownRetryAndHonestOmission(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{
		InstantStreaming:         true,
		IncludeMilestoneFixtures: true,
	})
	a := NewApp(mc, Options{Lang: LangZH, Theme: ThemeDark})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	// Switch to retry milestone session which has full ContextUsage breakdown + Definitions + ModelRetry.Active.
	retryKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-milestone-retry"}
	selectSessionAndWait(t, tt, a, retryKey, false)
	settleFrames(tt)

	if err := tt.Click("上下文窗口"); err != nil {
		t.Fatalf("open context popover: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	settleFrames(tt)

	for _, want := range []string{
		"上次读取的 64%，正在重试",
		"64%",
		"128,450 / 200,000 Token",
		"剩余 71,550 Token",
		"最近一次调用",
		"缓存命中 86%",
		"非缓存输入",
		"12,400",
		"缓存读取",
		"108,200",
		"缓存写入",
		"5,120",
		"输出",
		"2,180",
		"推理",
		"550",
		"可加载定义估算",
		"技能目录 · 3 个 MCP 服务",
		"~8.4k Token",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in context popover; texts=%v", want, tt.Texts())
		}
	}

	// Verify the steady-state dark popover surface renders opaque #1d1d20 after enter animation finishes.
	headerRect, ok := tt.Find("最近一次调用")
	if !ok {
		t.Fatal("missing section header rect")
	}
	img := tt.Image()
	// Sample a blank background spot inside the popover panel to the right of "非缓存输入" row.
	sx := int(headerRect.X + headerRect.W + 12)
	sy := int(headerRect.Y + headerRect.H/2)
	if sx >= 0 && sx < img.Bounds().Dx() && sy >= 0 && sy < img.Bounds().Dy() {
		r, g, b, _ := img.At(sx, sy).RGBA()
		r8, g8, b8 := uint8(r>>8), uint8(g>>8), uint8(b>>8)
		// Dark colSurfaceRaised is #1d1d20 (29, 29, 32); tolerate slight rounding.
		if absDiffU8(r8, 0x1d) > 6 || absDiffU8(g8, 0x1d) > 6 || absDiffU8(b8, 0x20) > 6 {
			t.Fatalf("steady-state context popover background at (%d,%d) = #%02x%02x%02x, want opaque #1d1d20", sx, sy, r8, g8, b8)
		}
	}

	// Switch to English and verify i18n strings keep "Token" terminology.
	a.lang.Set(LangEN)
	settleFrames(tt)
	for _, want := range []string{
		"Last read 64%, retrying",
		"Context window",
		"128,450 / 200,000 Token",
		"71,550 Token remaining",
		"Last call",
		"Cache hit 86%",
		"Loadable definitions est.",
		"~8.4k Token",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing EN %q in context popover; texts=%v", want, tt.Texts())
		}
	}

	// Honest omission: when provider omits cacheWrite, reasoning, definitions, and retry is inactive,
	// none of those sections appear.
	a.lang.Set(LangZH)
	sess := a.activeSess.Peek()
	sess.ModelRetry = nil
	sess.Usage = protocol.ContextUsage{
		Tokens: protocol.Int64Ptr(10000),
		Window: 200000,
		LastCall: &protocol.TokenBreakdown{
			Input:     protocol.Int64Ptr(8000),
			CacheRead: protocol.Int64Ptr(1000),
			Output:    protocol.Int64Ptr(1000),
		},
	}
	a.activeSess.Set(sess)
	settleFrames(tt)

	for _, forbidden := range []string{"缓存写入", "推理", "可加载定义估算", "正在重试"} {
		if tt.HasText(forbidden) {
			t.Fatalf("should omit unreported %q, got texts=%v", forbidden, tt.Texts())
		}
	}
	if !tt.HasText("非缓存输入") || !tt.HasText("缓存读取") || !tt.HasText("输出") {
		t.Fatalf("expected reported rows to stay visible, texts=%v", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}

func absDiffU8(a, b uint8) uint8 {
	if a > b {
		return a - b
	}
	return b - a
}

func TestTurnUsageDesktopPopoverAndHonestOmission(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, a.View, 1280, 800)
	defer tt.Close()
	settleFrames(tt)

	// Open sess-codex-stream which has completed turn t-2 with multi-model TurnUsage.
	codexKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	selectSessionAndWait(t, tt, a, codexKey, false)
	settleFrames(tt)

	const trigger = "本轮用量：12.3k Token"
	if !tt.HasText(trigger) {
		t.Fatalf("missing footer turn usage trigger %q; texts=%v", trigger, tt.Texts())
	}
	if err := tt.Click(trigger); err != nil {
		t.Fatalf("click turn usage trigger: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)

	for _, want := range []string{
		"本轮用量",
		"4 次调用",
		"12,340",
		"Token",
		"82%",
		"缓存命中",
		"非缓存输入",
		"1,420",
		"12%",
		"缓存读取",
		"8,960",
		"73%",
		"缓存写入",
		"540",
		"输出",
		"1,100",
		"推理",
		"320",
		"模型拆分",
		"gpt-5.4",
		"主模型",
		"9.8k",
		"79%",
		"gpt-5.4-mini",
		"子任务",
		"2.5k",
		"21%",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in turn usage desktop popover; texts=%v", want, tt.Texts())
		}
	}

	// Escape dismisses the popover.
	tt.Key(0, myui.KeyEscape)
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText("模型拆分") {
		t.Fatal("Escape did not dismiss turn usage popover")
	}

	// When provider omits call count, cacheWrite, and reasoning, those rows and call count are omitted.
	sess := a.activeSess.Peek()
	sess.TurnUsages = map[string]protocol.TurnUsage{
		"t-2": {
			Tokens: protocol.TokenBreakdown{
				Input:  protocol.Int64Ptr(1200),
				Output: protocol.Int64Ptr(300),
				Total:  protocol.Int64Ptr(1500),
			},
			Models: []protocol.ModelUsage{
				{
					Model: "claude-sonnet-4-6",
					Role:  "primary",
					Tokens: protocol.TokenBreakdown{
						Input:  protocol.Int64Ptr(1200),
						Output: protocol.Int64Ptr(300),
						Total:  protocol.Int64Ptr(1500),
					},
				},
			},
		},
	}
	a.activeSess.Set(sess)
	settleFrames(tt)

	if err := tt.Click("本轮用量：1.5k Token"); err != nil {
		t.Fatalf("reopen turn usage popover: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	settleFrames(tt)
	for _, forbidden := range []string{"次调用", "缓存写入", "推理"} {
		if tt.HasText(forbidden) {
			t.Fatalf("unreported metric %q should be omitted; texts=%v", forbidden, tt.Texts())
		}
	}

	// Unknown model roles keep model name and token value without fabricating a role label,
	// while explicit "auxiliary" and "subagent" roles render their labels.
	sess.TurnUsages = map[string]protocol.TurnUsage{
		"t-2": {
			Tokens: protocol.TokenBreakdown{
				Input:  protocol.Int64Ptr(1900),
				Output: protocol.Int64Ptr(500),
				Total:  protocol.Int64Ptr(2400),
			},
			Models: []protocol.ModelUsage{
				{
					Model: "claude-sonnet-4-6",
					Role:  "primary",
					Tokens: protocol.TokenBreakdown{
						Input:  protocol.Int64Ptr(1200),
						Output: protocol.Int64Ptr(300),
						Total:  protocol.Int64Ptr(1500),
					},
				},
				{
					Model: "claude-haiku-4-5",
					Role:  "auxiliary",
					Tokens: protocol.TokenBreakdown{
						Input:  protocol.Int64Ptr(400),
						Output: protocol.Int64Ptr(100),
						Total:  protocol.Int64Ptr(500),
					},
				},
				{
					Model: "claude-unknown-helper",
					Role:  "",
					Tokens: protocol.TokenBreakdown{
						Input:  protocol.Int64Ptr(300),
						Output: protocol.Int64Ptr(100),
						Total:  protocol.Int64Ptr(400),
					},
				},
			},
		},
	}
	a.activeSess.Set(sess)
	settleFrames(tt)
	for _, want := range []string{"claude-sonnet-4-6", "主模型", "claude-haiku-4-5", "辅助", "claude-unknown-helper", "400"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in multi-role model split; texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText("子任务") {
		t.Fatalf("unknown/auxiliary roles must not fabricate 子任务 label; texts=%v", tt.Texts())
	}

	// Old Engine / no TurnUsage data: footer renders NO empty trigger.
	sess.TurnUsages = nil
	a.activeSess.Set(sess)
	settleFrames(tt)
	if tt.HasText("本轮用量") {
		t.Fatalf("empty TurnUsages should not render footer trigger; texts=%v", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}

func TestTurnUsageMobileSheetAndTouchTarget(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	tt := newUITester(t, a.View, 390, 844)
	defer tt.Close()
	settleFrames(tt)

	codexKey := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	selectSessionAndWait(t, tt, a, codexKey, true)
	settleFrames(tt)

	const trigger = "本轮用量：12.3k Token"
	rect, ok := tt.Find(trigger)
	if !ok {
		t.Fatalf("missing mobile turn usage trigger %q; texts=%v", trigger, tt.Texts())
	}
	if rect.H < 44 {
		t.Fatalf("mobile turn usage trigger height = %.1f, want >= 44 DIP", rect.H)
	}

	if err := tt.Click(trigger); err != nil {
		t.Fatalf("open mobile turn usage sheet: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)

	for _, want := range []string{
		"本轮用量",
		"12,340",
		"Token",
		"4 次模型调用",
		"82%",
		"缓存命中",
		"非缓存输入",
		"模型拆分",
		"gpt-5.4",
		"9.8k",
	} {
		r, found := tt.Find(want)
		if !found {
			t.Fatalf("missing %q in mobile sheet; texts=%v", want, tt.Texts())
		}
		if r.X < 0 || r.X+r.W > 390 || r.Y < 0 || r.Y+r.H > 844 {
			t.Fatalf("%q outside mobile viewport 390x844: %+v", want, r)
		}
	}

	if err := tt.Click("关闭本轮用量"); err != nil {
		t.Fatalf("close mobile turn usage sheet: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	settleFrames(tt)
	if tt.HasText("模型拆分") {
		t.Fatal("mobile sheet did not close")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %v", u)
	}
}
