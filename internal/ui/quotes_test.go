package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func TestPrepareAndParseUserQuotedMessage(t *testing.T) {
	t.Run("plain message stays unchanged", func(t *testing.T) {
		raw := "普通消息，没有引用\n\n> 正文后面出现的引用符号不应被误拆"
		if got := prepareQuotedMessage(raw, nil); got != raw {
			t.Fatalf("prepareQuotedMessage with nil quotes = %q, want %q", got, raw)
		}
		quotes, body := parseUserQuotedMessage(raw)
		if len(quotes) != 0 || body != raw {
			t.Fatalf("parseUserQuotedMessage(%q) = (%+v, %q), want (nil, original)", raw, quotes, body)
		}
	})

	t.Run("single quote round-trip", func(t *testing.T) {
		q := []quoteItem{{
			kind:      quoteReply,
			text:      "超时后会直接忽略 ErrSessionBusy 并强制删除会话记录",
			sourceRow: "row-1",
		}}
		body := "不能忽略 ErrSessionBusy，busy 时必须继续重试。"
		wire := prepareQuotedMessage(body, q)
		wantWire := "> 超时后会直接忽略 ErrSessionBusy 并强制删除会话记录\n\n不能忽略 ErrSessionBusy，busy 时必须继续重试。"
		if wire != wantWire {
			t.Fatalf("wire = %q, want %q", wire, wantWire)
		}
		parsed, gotBody := parseUserQuotedMessage(wire)
		if len(parsed) != 1 || parsed[0].text != q[0].text || parsed[0].comment != "" || gotBody != body {
			t.Fatalf("parsed = (%+v, %q), want (%q, %q)", parsed, gotBody, q[0].text, body)
		}
	})

	t.Run("commented quotes round-trip with and without main body", func(t *testing.T) {
		qs := []quoteItem{
			{kind: quoteReply, text: "不改协议的话引用", comment: "先走正文前导块，避免破坏旧客户端"},
			{kind: quoteReply, text: "取消父会话时只需停止当前回合", comment: "旧子代理也要逐个取消"},
		}
		body := "请把这两处一起修掉。"
		wire := prepareQuotedMessage(body, qs)
		wantWire := "> 不改协议的话引用\n先走正文前导块，避免破坏旧客户端\n\n> 取消父会话时只需停止当前回合\n旧子代理也要逐个取消\n\n请把这两处一起修掉。"
		if wire != wantWire {
			t.Fatalf("wire = %q, want %q", wire, wantWire)
		}
		parsed, gotBody := parseUserQuotedMessage(wire)
		if len(parsed) != 2 {
			t.Fatalf("expected 2 quotes, got %d (%+v)", len(parsed), parsed)
		}
		if parsed[0].text != "不改协议的话引用" || parsed[0].comment != "先走正文前导块，避免破坏旧客户端" {
			t.Fatalf("parsed[0] = %+v", parsed[0])
		}
		if parsed[1].text != "取消父会话时只需停止当前回合" || parsed[1].comment != "旧子代理也要逐个取消" {
			t.Fatalf("parsed[1] = %+v", parsed[1])
		}
		if gotBody != body {
			t.Fatalf("body = %q, want %q", gotBody, body)
		}

		// Commented quote without bottom composer body.
		onlyWire := prepareQuotedMessage("", qs[:1])
		if onlyWire != "> 不改协议的话引用\n先走正文前导块，避免破坏旧客户端" {
			t.Fatalf("onlyWire = %q", onlyWire)
		}
		onlyParsed, onlyBody := parseUserQuotedMessage(onlyWire)
		if len(onlyParsed) != 1 || onlyParsed[0].text != "不改协议的话引用" || onlyParsed[0].comment != "先走正文前导块，避免破坏旧客户端" || onlyBody != "" {
			t.Fatalf("onlyParsed = (%+v, %q)", onlyParsed, onlyBody)
		}
	})

	t.Run("mixed plain and commented quotes stay separated", func(t *testing.T) {
		qs := []quoteItem{
			{kind: quoteReply, text: "第一段第一行\n\n第一段第二行"},
			{kind: quoteReply, text: "第二段说明", comment: "这里解释有误"},
			{kind: quoteReply, text: "第三段结论"},
		}
		body := "请按上面 3 点依次修正。"
		wire := prepareQuotedMessage(body, qs)
		wantWire := "> 第一段第一行\n>\n> 第一段第二行\n\n> 第二段说明\n这里解释有误\n\n> 第三段结论\n\n请按上面 3 点依次修正。"
		if wire != wantWire {
			t.Fatalf("wire = %q, want %q", wire, wantWire)
		}
		parsed, gotBody := parseUserQuotedMessage(wire)
		if len(parsed) != 3 {
			t.Fatalf("expected 3 quotes, got %d (%+v)", len(parsed), parsed)
		}
		if parsed[0].text != "第一段第一行\n\n第一段第二行" || parsed[0].comment != "" {
			t.Fatalf("parsed[0] = %+v", parsed[0])
		}
		if parsed[1].text != "第二段说明" || parsed[1].comment != "这里解释有误" {
			t.Fatalf("parsed[1] = %+v", parsed[1])
		}
		if parsed[2].text != "第三段结论" || parsed[2].comment != "" {
			t.Fatalf("parsed[2] = %+v", parsed[2])
		}
		if gotBody != body {
			t.Fatalf("body = %q, want %q", gotBody, body)
		}
	})

	t.Run("quotes without user body", func(t *testing.T) {
		qs := []quoteItem{{kind: quoteReply, text: "只发送引用段落"}}
		wire := prepareQuotedMessage("", qs)
		if wire != "> 只发送引用段落" {
			t.Fatalf("wire = %q, want %q", wire, "> 只发送引用段落")
		}
		parsed, gotBody := parseUserQuotedMessage(wire)
		if len(parsed) != 1 || parsed[0].text != "只发送引用段落" || parsed[0].comment != "" || gotBody != "" {
			t.Fatalf("parsed = (%+v, %q)", parsed, gotBody)
		}
	})

	t.Run("preview collapses whitespace and strips object replacement", func(t *testing.T) {
		got := quotePreviewText("第一行 \uFFFC\n  第二行\t第三行")
		if got != "第一行 第二行 第三行" {
			t.Fatalf("quotePreviewText = %q", got)
		}
		long := strings.Repeat("字", 200)
		truncated := quotePreviewText(long)
		if !strings.HasSuffix(truncated, "…") || len([]rune(truncated)) > 162 {
			t.Fatalf("expected truncated preview with ellipsis, got len=%d %q", len([]rune(truncated)), truncated)
		}
	})
}

func seedQuoteConversation(t *testing.T, lang Lang, theme ThemeMode, fillers int) (*App, *client.MockClient, client.SessionKey, string, string) {
	t.Helper()
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mc, Options{Lang: lang, Theme: theme})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	sess, _, _, err := mc.SessionDetail(key)
	if err != nil {
		t.Fatalf("SessionDetail(%v): %v", key, err)
	}
	sess.Draft = ""

	earlyID := "quote-early-reply"
	latestID := "quote-latest-reply"
	var items []client.Item
	items = append(items, client.Item{
		ID:       "quote-u-0",
		TurnID:   "qt-0",
		Kind:     client.ItemUserMessage,
		Markdown: "请检查工作树删除流程和状态机边界。",
	})
	items = append(items, client.Item{
		ID:       earlyID,
		TurnID:   "qt-0",
		Kind:     client.ItemAssistantMessage,
		Markdown: "第一处结论：超时后会直接忽略 ErrSessionBusy 并强制删除会话记录。\n\n第二处结论：取消父会话时只需停止当前回合，无需遍历旧的子代理。",
	})
	for i := 1; i <= fillers; i++ {
		items = append(items, client.Item{
			ID:       fmt.Sprintf("quote-filler-%02d", i),
			TurnID:   fmt.Sprintf("qt-f-%d", i),
			Kind:     client.ItemAssistantMessage,
			Markdown: fmt.Sprintf("中间排查日志 #%d：用于拉开列表滚动距离以验证跳回原段定位。", i),
		})
	}
	items = append(items, client.Item{
		ID:       latestID,
		TurnID:   "qt-last",
		Kind:     client.ItemAssistantMessage,
		Markdown: "前端状态机说明：删除确认弹窗关闭后立即清除 stopping 标记。\n\n工作树保留说明：已确认保留的工作树必须先写入 keep 标记再删除会话。",
	})

	app.mountSession(key, sess, items, nil, false)
	return app, mc, key, earlyID, latestID
}

func dragSelectParagraph(t *testing.T, tt *myui.Tester, needle string) {
	t.Helper()
	r, ok := tt.Find(needle)
	if !ok {
		t.Fatalf("could not find paragraph containing %q; visible texts=%v", needle, tt.Texts())
	}
	from := myui.Point{X: r.X + 4, Y: r.Y + r.H/2}
	to := myui.Point{X: r.X + min(r.W-4, 220), Y: r.Y + r.H/2}
	tt.Drag(from, to)
	settleFrames(tt)
}

func TestReplySelectionQuoteVsInlineComment(t *testing.T) {
	app, _, _, _, latestID := seedQuoteConversation(t, LangZH, ThemeLight, 0)
	tt := newUITester(t, app.View, 1200, 760)
	defer tt.Close()
	settleFrames(tt)

	// 1. Select text and click "引用": adds plain quote chip directly into composer and focuses composer.
	dragSelectParagraph(t, tt, "前端状态机说明：删除确认弹窗关闭后立即清除 stopping 标记。")

	waitForUI(t, tt, 2*time.Second, "selection popover visible", func() bool {
		return tt.HasText("引用") && tt.HasText("回复")
	})
	if app.quote.selection.Peek().rowID != latestID {
		t.Fatalf("selection rowID = %q, want %q", app.quote.selection.Peek().rowID, latestID)
	}
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("untracked signal reads with selection popover open: %v", untracked)
	}

	if err := tt.Click("引用"); err != nil {
		t.Fatalf("click 引用: %v", err)
	}
	settleFrames(tt)
	if app.quote.selection.Peek().gen != 0 {
		t.Fatalf("expected selection popover to close after clicking 引用")
	}
	quotes := app.compose.quotes.Peek()
	if len(quotes) != 1 || quotes[0].sourceRow != latestID || quotes[0].comment != "" {
		t.Fatalf("expected 1 plain quote from %q, got %+v", latestID, quotes)
	}
	if !tt.HasText("来自回复 · 点击跳回原段") {
		t.Fatalf("expected single quote chip source hint; texts=%v", tt.Texts())
	}
	if app.composerEl == nil || !app.composerEl.Focused() {
		t.Fatalf("clicking 引用 should focus the composer ready to type")
	}

	// 2. Select a second paragraph and click "回复": opens inline comment card right above the selection.
	dragSelectParagraph(t, tt, "工作树保留说明：已确认保留的工作树必须先写入 keep 标记再删除会话。")
	waitForUI(t, tt, 2*time.Second, "second selection popover visible", func() bool {
		return tt.HasText("引用") && tt.HasText("回复")
	})
	if err := tt.Click("回复"); err != nil {
		t.Fatalf("click 回复: %v", err)
	}
	settleFrames(tt)

	if !app.quote.replying.Peek() {
		t.Fatalf("expected replying inline comment mode to be active")
	}
	if !tt.HasText("加入") || slices.Contains(tt.Texts(), "引用") {
		t.Fatalf("expected inline comment card with 加入 button; texts=%v", tt.Texts())
	}
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("untracked signal reads with inline comment card open: %v", untracked)
	}

	// Empty Enter and clicking disabled 加入 do not submit.
	tt.Key(0, myui.KeyEnter)
	_ = tt.Click("加入")
	settleFrames(tt)
	if len(app.compose.quotes.Peek()) != 1 || !app.quote.replying.Peek() {
		t.Fatalf("empty comment should not submit; quotes=%d replying=%v", len(app.compose.quotes.Peek()), app.quote.replying.Peek())
	}

	// Refocus inline comment input and verify IME composition Enter does not submit prematurely.
	if err := tt.Focus("评论内容"); err != nil {
		t.Fatalf("focus inline comment input: %v", err)
	}
	settleFrames(tt)
	tt.Compose("pinglun", 7)
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if len(app.compose.quotes.Peek()) != 1 || !app.quote.replying.Peek() {
		t.Fatalf("IME Enter should not submit inline comment; quotes=%d replying=%v", len(app.compose.quotes.Peek()), app.quote.replying.Peek())
	}

	// Commit comment text and click 加入 -> adds commented quote to composer and closes card.
	tt.Compose("", 0)
	tt.Type("这里必须先持久化 keep 标记")
	settleFrames(tt)
	if err := tt.Click("加入"); err != nil {
		t.Fatalf("click 加入: %v", err)
	}
	settleFrames(tt)
	if app.quote.selection.Peek().gen != 0 || app.quote.replying.Peek() {
		t.Fatalf("expected inline comment card to close after 加入")
	}
	quotes = app.compose.quotes.Peek()
	if len(quotes) != 2 || quotes[1].comment != "这里必须先持久化 keep 标记" {
		t.Fatalf("expected 2nd item with inline comment, got %+v", quotes)
	}
	if !tt.HasText("2 条评论 · 会和下面的话一起发出") || !tt.HasText("这里必须先持久化 keep 标记") {
		t.Fatalf("expected merged multi-quote tray showing inline comment; texts=%v", tt.Texts())
	}

	// 3. Open inline comment card again and submit with Enter key.
	dragSelectParagraph(t, tt, "前端状态机说明：删除确认弹窗关闭后立即清除 stopping 标记。")
	waitForUI(t, tt, 2*time.Second, "third selection popover visible", func() bool {
		return tt.HasText("回复")
	})
	if err := tt.Click("回复"); err != nil {
		t.Fatalf("click 回复 (3rd): %v", err)
	}
	settleFrames(tt)
	tt.Type("stopping 标记要保留到删除结束")
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if app.quote.selection.Peek().gen != 0 || len(app.compose.quotes.Peek()) != 3 {
		t.Fatalf("expected Enter to submit inline comment; gen=%d quotes=%d", app.quote.selection.Peek().gen, len(app.compose.quotes.Peek()))
	}
	if !tt.HasText("3 条评论 · 会和下面的话一起发出") {
		t.Fatalf("expected 3 comments header; texts=%v", tt.Texts())
	}

	// 4. Open inline comment card and press Escape to dismiss without adding.
	dragSelectParagraph(t, tt, "工作树保留说明：已确认保留的工作树必须先写入 keep 标记再删除会话。")
	waitForUI(t, tt, 2*time.Second, "fourth selection popover visible", func() bool {
		return tt.HasText("回复")
	})
	if err := tt.Click("回复"); err != nil {
		t.Fatalf("click 回复 (4th): %v", err)
	}
	settleFrames(tt)
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if app.quote.selection.Peek().gen != 0 || app.quote.replying.Peek() {
		t.Fatalf("expected Escape to dismiss inline comment card")
	}
	if len(app.compose.quotes.Peek()) != 3 {
		t.Fatalf("Escape should not add a comment; got %d", len(app.compose.quotes.Peek()))
	}
}

func TestQuoteChipJumpBackAndHighlight(t *testing.T) {
	app, _, _, earlyID, _ := seedQuoteConversation(t, LangZH, ThemeDark, 24)
	tt := newUITester(t, app.View, 1200, 760)
	defer tt.Close()
	settleFrames(tt)

	// Start at bottom; early assistant reply is scrolled out of view.
	if rowVisibleInList(app, earlyID) {
		t.Fatalf("expected early row %q to start scrolled out of view", earlyID)
	}

	quoteText := "超时后会直接忽略 ErrSessionBusy 并强制删除会话记录"
	app.addReplyComment(earlyID, quoteText, "不能忽略 ErrSessionBusy")
	settleFrames(tt)
	if !tt.HasText("不能忽略 ErrSessionBusy") {
		t.Fatalf("expected single commented chip to show comment text; texts=%v", tt.Texts())
	}

	if err := tt.Click(quoteText); err != nil {
		t.Fatalf("click single quote chip: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "jumped to early row", func() bool {
		return rowVisibleInList(app, earlyID)
	})
	hl := app.quote.highlight.Peek()
	if hl.rowID != earlyID || !slices.Contains(hl.terms, quoteText) {
		t.Fatalf("expected temporary highlight on %q with term %q, got %+v", earlyID, quoteText, hl)
	}
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("untracked signal reads after jump back: %v", untracked)
	}

	// Missing target row degrades gracefully with a toast.
	app.jumpToQuote(quoteItem{kind: quoteReply, text: "missing", sourceRow: "nonexistent-row"})
	settleFrames(tt)
	if !tt.HasText(quoteTargetMissingToast[LangZH]) {
		t.Fatalf("expected missing target toast %q; texts=%v", quoteTargetMissingToast[LangZH], tt.Texts())
	}
}

func TestQuoteMultiTrayExpandCollapseRemoveClearAndMobile(t *testing.T) {
	t.Run("desktop expand collapse remove and clear", func(t *testing.T) {
		app, _, _, earlyID, latestID := seedQuoteConversation(t, LangZH, ThemeDark, 0)
		tt := newUITester(t, app.View, 1200, 760)
		defer tt.Close()
		settleFrames(tt)

		q1 := "超时后会直接忽略 ErrSessionBusy"
		q2 := "取消父会话时只需停止当前回合"
		q3 := "删除确认弹窗关闭后立即清除 stopping 标记"
		app.addReplyQuote(earlyID, q1, false)
		app.addReplyComment(earlyID, q2, "旧子代理也要取消")
		// Duplicate target + comment is deduplicated.
		app.addReplyComment(earlyID, q2, "旧子代理也要取消")
		if len(app.compose.quotes.Peek()) != 2 {
			t.Fatalf("expected duplicate comment to be deduplicated, got %d", len(app.compose.quotes.Peek()))
		}
		settleFrames(tt)

		// Desktop defaults to expanded multi-quote tray.
		if !tt.HasText("2 条评论 · 会和下面的话一起发出") || !slices.Contains(tt.Texts(), q1) || !slices.Contains(tt.Texts(), "旧子代理也要取消") {
			t.Fatalf("expected expanded desktop multi-quote tray; texts=%v", tt.Texts())
		}

		// Collapse tray.
		if err := tt.Click("收起评论"); err != nil {
			t.Fatalf("click collapse: %v", err)
		}
		settleFrames(tt)
		if slices.Contains(tt.Texts(), q1) || slices.Contains(tt.Texts(), "旧子代理也要取消") || !tt.HasText("2 条评论 · 会和下面的话一起发出") || !tt.HasText("展开评论") {
			t.Fatalf("expected collapsed tray to hide quote rows; texts=%v", tt.Texts())
		}

		// Expand tray back.
		if err := tt.Click("展开评论"); err != nil {
			t.Fatalf("click expand: %v", err)
		}
		settleFrames(tt)
		if !slices.Contains(tt.Texts(), q1) || !slices.Contains(tt.Texts(), "旧子代理也要取消") {
			t.Fatalf("expected expanded tray to reveal quote rows again")
		}

		// Removing 1 of 2 transitions back to single chip (showing the remaining commented item).
		app.compose.removeQuote(app.compose.quotes.Peek()[0].id)
		settleFrames(tt)
		if tt.HasText("2 条评论 · 会和下面的话一起发出") || !slices.Contains(tt.Texts(), "旧子代理也要取消") {
			t.Fatalf("expected single commented chip after removing down to 1; texts=%v", tt.Texts())
		}

		// Add 2 more (total 3) and click 清空.
		app.addReplyQuote(earlyID, q1, false)
		app.addReplyQuote(latestID, q3, false)
		settleFrames(tt)
		if !tt.HasText("3 条评论 · 会和下面的话一起发出") {
			t.Fatalf("expected 3 comments header; texts=%v", tt.Texts())
		}
		if err := tt.Click("清空"); err != nil {
			t.Fatalf("click 清空: %v", err)
		}
		settleFrames(tt)
		if len(app.compose.quotes.Peek()) != 0 {
			t.Fatalf("expected quotes cleared, got %d", len(app.compose.quotes.Peek()))
		}
		if untracked := tt.Untracked(); len(untracked) > 0 {
			t.Fatalf("untracked signal reads: %v", untracked)
		}
	})

	t.Run("mobile narrow width defaults to collapsed tray and toggles cleanly", func(t *testing.T) {
		app, _, key, earlyID, latestID := seedQuoteConversation(t, LangZH, ThemeLight, 0)
		tt := newUITester(t, app.View, 390, 844)
		defer tt.Close()
		app.router.Replace(fmt.Sprintf("/session/%s/%s", key.HostID, key.SessionID))
		settleFrames(tt)

		q1 := "第一条窄屏引用文本"
		q2 := "第二条窄屏引用文本"
		app.addReplyComment(earlyID, q1, "窄屏评论一")
		app.addReplyQuote(latestID, q2, false)
		settleFrames(tt)

		// Mobile defaults to collapsed multi-quote tray to preserve viewport space.
		if !tt.HasText("2 条评论 · 会和下面的话一起发出") {
			t.Fatalf("expected mobile collapsed header; texts=%v", tt.Texts())
		}
		if slices.Contains(tt.Texts(), "窄屏评论一") {
			t.Fatalf("expected mobile tray to start collapsed")
		}
		if err := tt.Click("展开评论"); err != nil {
			t.Fatalf("click expand on mobile: %v", err)
		}
		settleFrames(tt)
		if !slices.Contains(tt.Texts(), "窄屏评论一") || !slices.Contains(tt.Texts(), q2) {
			t.Fatalf("expected mobile tray rows visible after expand")
		}
		if untracked := tt.Untracked(); len(untracked) > 0 {
			t.Fatalf("untracked signal reads on mobile: %v", untracked)
		}
	})
}

func TestQuoteSendHistoryAndEnglishCopy(t *testing.T) {
	app, mc, key, earlyID, latestID := seedQuoteConversation(t, LangEN, ThemeLight, 0)
	tt := newUITester(t, app.View, 1200, 760)
	defer tt.Close()
	settleFrames(tt)

	// Verify English copy for selection popover, inline comment card, and multi tray.
	dragSelectParagraph(t, tt, "前端状态机说明：删除确认弹窗关闭后立即清除 stopping 标记。")
	waitForUI(t, tt, 2*time.Second, "EN selection popover", func() bool {
		return tt.HasText("Quote") && tt.HasText("Reply")
	})
	if err := tt.Click("Reply"); err != nil {
		t.Fatalf("click Reply: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("Add") {
		t.Fatalf("expected English inline comment Add button; texts=%v", tt.Texts())
	}
	tt.Type("Keep stopping set until delete completes")
	settleFrames(tt)
	if err := tt.Click("Add"); err != nil {
		t.Fatalf("click Add: %v", err)
	}
	settleFrames(tt)

	app.addReplyQuote(earlyID, "Ignore ErrSessionBusy after timeout", false)
	settleFrames(tt)
	if !tt.HasText("2 comments · will be sent with your message") || !tt.HasText("Clear") {
		t.Fatalf("expected English multi-quote tray copy; texts=%v", tt.Texts())
	}

	// Send with user correction text.
	correction := "Please fix both state transitions before merging."
	app.draft.Set(correction)
	settleFrames(tt)
	app.sendMessage()
	waitForUI(t, tt, 2*time.Second, "sent quoted message appears in history", func() bool {
		return len(app.compose.quotes.Peek()) == 0 && tt.HasText(correction)
	})
	settleFrames(tt)

	// Verify what reached the Engine/Agent pairs inline comment with its quote and separates user body.
	_, items, _, err := mc.SessionDetail(key)
	if err != nil {
		t.Fatalf("SessionDetail: %v", err)
	}
	var lastUser string
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == client.ItemUserMessage {
			lastUser = items[i].Markdown
			break
		}
	}
	if !strings.HasPrefix(lastUser, "> ") ||
		!strings.Contains(lastUser, "\nKeep stopping set until delete completes\n\n> Ignore ErrSessionBusy after timeout\n\n"+correction) {
		t.Fatalf("unexpected serialized message sent to Agent:\n%s", lastUser)
	}
	// Verify historical user bubble displays quote, inline comment, and user message visibly.
	if !tt.HasText("Keep stopping set until delete completes") || !tt.HasText("Ignore ErrSessionBusy after timeout") || !tt.HasText(correction) {
		t.Fatalf("expected historical user bubble to show quote, inline comment, and user text; texts=%v", tt.Texts())
	}
	if latestID == "" {
		t.Fatal("sanity check")
	}
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("untracked signal reads after send: %v", untracked)
	}
}

func TestQuoteDraftPersistenceQueueEditAndSessionSwitch(t *testing.T) {
	app, _, keyA, earlyID, _ := seedQuoteConversation(t, LangZH, ThemeLight, 0)
	keyB := client.SessionKey{HostID: "local-mac", SessionID: "sess-shoal-ui"}

	// Add commented quote on session A -> hasDraft must be true even with empty text.
	app.addReplyComment(earlyID, "第一条会话 A 的引用", "会话 A 的行内评论")
	if !app.hasDraft(keyA) {
		t.Fatalf("expected hasDraft(keyA) to be true when quotes exist")
	}

	// Switch to session B -> composer quotes clear, session A keeps saved quote.
	app.selectSession(keyB, false)
	if len(app.compose.quotes.Peek()) != 0 {
		t.Fatalf("expected empty quotes on session B, got %+v", app.compose.quotes.Peek())
	}
	if !app.hasDraft(keyA) {
		t.Fatalf("expected saved quotes on inactive session A to keep hasDraft true")
	}

	// Switch back to session A -> quotes + comment restored.
	app.selectSession(keyA, false)
	if got := app.compose.quotes.Peek(); len(got) != 1 || got[0].text != "第一条会话 A 的引用" || got[0].comment != "会话 A 的行内评论" {
		t.Fatalf("expected session A commented quote restored, got %+v", got)
	}

	// Queue a message with quotes while session is running, then edit it back into composer.
	running := app.activeSess.Peek()
	running.State = client.SessionRunning
	running.ActiveTurnID = "t-running"
	app.setActiveSession(running)
	app.draft.Set("运行中排队纠正")
	app.sendMessage()

	q := app.compose.queues[keyA]
	if len(q) != 1 || len(q[0].quotes) != 1 || q[0].quotes[0].comment != "会话 A 的行内评论" {
		t.Fatalf("expected queued message to retain commented quotes, got %+v", q)
	}
	if len(app.compose.quotes.Peek()) != 0 || app.draft.Peek() != "" {
		t.Fatalf("expected composer cleared after queuing")
	}
	if lbl := queuedLabel("", nil, q[0].quotes, LangZH); lbl != "会话 A 的行内评论" {
		t.Fatalf("queuedLabel for commented quote-only queued item = %q", lbl)
	}

	// Edit queued message brings commented quotes + text back into composer.
	app.editQueued(q[0].id)
	if app.draft.Peek() != "运行中排队纠正" || len(app.compose.quotes.Peek()) != 1 || app.compose.quotes.Peek()[0].comment != "会话 A 的行内评论" {
		t.Fatalf("editQueued did not restore draft and commented quotes: draft=%q quotes=%+v", app.draft.Peek(), app.compose.quotes.Peek())
	}

	// RestoreOnCancel parses a quoted+commented user message back into quote chips + body.
	app.draft.Set("")
	app.compose.clearQuotes()
	prefs := app.appPrefs.Peek()
	prefs.RestoreOnCancel = true
	app.appPrefs.Set(prefs)
	rows := append(slices.Clone(app.rows.Peek()), newTranscriptRow(client.Item{
		ID:       "quote-cancel-user",
		TurnID:   "t-running",
		Kind:     client.ItemUserMessage,
		Markdown: "> 原回复段落一\n第一条行内评论\n\n> 原回复段落二\n\n请重新修正这两处",
	}))
	app.setTranscriptRows(rows)
	app.cancelTurn()
	if got := app.draft.Peek(); got != "请重新修正这两处" {
		t.Fatalf("RestoreOnCancel draft = %q, want %q", got, "请重新修正这两处")
	}
	if got := app.compose.quotes.Peek(); len(got) != 2 || got[0].text != "原回复段落一" || got[0].comment != "第一条行内评论" || got[1].text != "原回复段落二" || got[1].comment != "" {
		t.Fatalf("RestoreOnCancel quotes = %+v", got)
	}
}
