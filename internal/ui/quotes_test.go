package ui

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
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
		wantWire := "> 不改协议的话引用\n- 先走正文前导块，避免破坏旧客户端\n\n> 取消父会话时只需停止当前回合\n- 旧子代理也要逐个取消\n\n请把这两处一起修掉。"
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
		if onlyWire != "> 不改协议的话引用\n- 先走正文前导块，避免破坏旧客户端" {
			t.Fatalf("onlyWire = %q", onlyWire)
		}
		onlyParsed, onlyBody := parseUserQuotedMessage(onlyWire)
		if len(onlyParsed) != 1 || onlyParsed[0].text != "不改协议的话引用" || onlyParsed[0].comment != "先走正文前导块，避免破坏旧客户端" || onlyBody != "" {
			t.Fatalf("onlyParsed = (%+v, %q)", onlyParsed, onlyBody)
		}
	})

	t.Run("comment starting with dash-space round-trips losslessly", func(t *testing.T) {
		qs := []quoteItem{
			{kind: quoteReply, text: "列表项测试引用", comment: "- 本身以短横线开头的评论"},
		}
		wire := prepareQuotedMessage("正文", qs)
		wantWire := "> 列表项测试引用\n- - 本身以短横线开头的评论\n\n正文"
		if wire != wantWire {
			t.Fatalf("wire = %q, want %q", wire, wantWire)
		}
		parsed, gotBody := parseUserQuotedMessage(wire)
		if len(parsed) != 1 || parsed[0].text != "列表项测试引用" || parsed[0].comment != "- 本身以短横线开头的评论" || gotBody != "正文" {
			t.Fatalf("parsed = (%+v, %q)", parsed, gotBody)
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
		wantWire := "> 第一段第一行\n>\n> 第一段第二行\n\n> 第二段说明\n- 这里解释有误\n\n> 第三段结论\n\n请按上面 3 点依次修正。"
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

	t.Run("non-quote markdown and invalid comment shapes stay plain text", func(t *testing.T) {
		cases := []struct {
			name string
			raw  string
		}{
			{"greater-than number", ">100 毫秒超时"},
			{"gte comparison", ">= 5 个并发请求"},
			{"shell append redirect", ">> out.log"},
			{"no space after angle", ">foo"},
			{"bare angle", ">"},
			{"blank blockquote", ">   \n\n正文"},
			{"lazy continuation line", "> a\nb"},
			{"multi-line bullet list", "> a\n- item1\n- item2"},
			{"empty bullet comment", "> a\n-   "},
			{"missing blank line before next quote", "> a\n- 评论\n> b"},
			{"invalid continuation without space", "> a\n>foo"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				parsed, body := parseUserQuotedMessage(tc.raw)
				if len(parsed) != 0 || body != tc.raw {
					t.Fatalf("parseUserQuotedMessage(%q) = (%+v, %q), want (nil, original)", tc.raw, parsed, body)
				}
			})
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

	// Commit comment text and click 加入 -> adds commented quote to composer, closes card, and focuses composer.
	addAnchor := app.quote.selection.Peek().sourceEl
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
	if app.composerEl == nil || !app.composerEl.Focused() {
		t.Fatalf("clicking 加入 should focus the composer instead of returning focus to transcript selection")
	}
	if addAnchor.Valid() && addAnchor.Focused() {
		t.Fatalf("transcript selection anchor should not regain focus after clicking 加入")
	}
	quotes = app.compose.quotes.Peek()
	if len(quotes) != 2 || quotes[1].comment != "这里必须先持久化 keep 标记" {
		t.Fatalf("expected 2nd item with inline comment, got %+v", quotes)
	}
	if !tt.HasText("1 条引用、1 条评论 · 会和下面的话一起发出") || !tt.HasText("这里必须先持久化 keep 标记") {
		t.Fatalf("expected merged multi-quote tray showing inline comment; texts=%v", tt.Texts())
	}

	// 3. Open inline comment card on the already-quoted first paragraph and submit with Enter:
	// upgrades quotes[0] in-place instead of appending a duplicate card.
	firstID := quotes[0].id
	dragSelectParagraph(t, tt, "前端状态机说明：删除确认弹窗关闭后立即清除 stopping 标记。")
	waitForUI(t, tt, 2*time.Second, "third selection popover visible", func() bool {
		return tt.HasText("回复")
	})
	enterAnchor := app.quote.selection.Peek().sourceEl
	if err := tt.Click("回复"); err != nil {
		t.Fatalf("click 回复 (3rd): %v", err)
	}
	settleFrames(tt)
	tt.Type("stopping 标记要保留到删除结束")
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	quotes = app.compose.quotes.Peek()
	if app.quote.selection.Peek().gen != 0 || len(quotes) != 2 {
		t.Fatalf("expected Enter to upgrade existing quote in-place; gen=%d quotes=%d", app.quote.selection.Peek().gen, len(quotes))
	}
	if quotes[0].id != firstID || quotes[0].comment != "stopping 标记要保留到删除结束" {
		t.Fatalf("expected quotes[0] upgraded in-place preserving id=%d, got %+v", firstID, quotes[0])
	}
	if app.composerEl == nil || !app.composerEl.Focused() {
		t.Fatalf("pressing Enter in inline comment card should focus the composer")
	}
	if enterAnchor.Valid() && enterAnchor.Focused() {
		t.Fatalf("transcript selection anchor should not regain focus after Enter submit")
	}
	if !tt.HasText("2 条评论 · 会和下面的话一起发出") {
		t.Fatalf("expected 2 comments header; texts=%v", tt.Texts())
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
	if len(app.compose.quotes.Peek()) != 2 {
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
	app.addReplyComment(earlyID, quoteText, "不能忽略 ErrSessionBusy", false)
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
		app.addReplyComment(earlyID, q2, "旧子代理也要取消", false)
		// Duplicate target + comment is deduplicated.
		app.addReplyComment(earlyID, q2, "旧子代理也要取消", false)
		if len(app.compose.quotes.Peek()) != 2 {
			t.Fatalf("expected duplicate comment to be deduplicated, got %d", len(app.compose.quotes.Peek()))
		}
		settleFrames(tt)

		// Desktop defaults to expanded multi-quote tray.
		if !tt.HasText("1 条引用、1 条评论 · 会和下面的话一起发出") || !slices.Contains(tt.Texts(), q1) || !slices.Contains(tt.Texts(), "旧子代理也要取消") {
			t.Fatalf("expected expanded desktop multi-quote tray; texts=%v", tt.Texts())
		}

		// Collapse tray.
		if err := tt.Click("收起引用与评论"); err != nil {
			t.Fatalf("click collapse: %v", err)
		}
		settleFrames(tt)
		if slices.Contains(tt.Texts(), q1) || slices.Contains(tt.Texts(), "旧子代理也要取消") || !tt.HasText("1 条引用、1 条评论 · 会和下面的话一起发出") || !tt.HasText("展开引用与评论") {
			t.Fatalf("expected collapsed tray to hide quote rows; texts=%v", tt.Texts())
		}

		// Expand tray back.
		if err := tt.Click("展开引用与评论"); err != nil {
			t.Fatalf("click expand: %v", err)
		}
		settleFrames(tt)
		if !slices.Contains(tt.Texts(), q1) || !slices.Contains(tt.Texts(), "旧子代理也要取消") {
			t.Fatalf("expected expanded tray to reveal quote rows again")
		}

		// Removing 1 of 2 transitions back to single chip (showing the remaining commented item).
		app.compose.removeQuote(app.compose.quotes.Peek()[0].id)
		settleFrames(tt)
		if tt.HasText("1 条引用、1 条评论 · 会和下面的话一起发出") || !slices.Contains(tt.Texts(), "旧子代理也要取消") {
			t.Fatalf("expected single commented chip after removing down to 1; texts=%v", tt.Texts())
		}

		// Add 2 more (total 3: 2 plain + 1 commented) and click 清空.
		app.addReplyQuote(earlyID, q1, false)
		app.addReplyQuote(latestID, q3, false)
		settleFrames(tt)
		if !tt.HasText("2 条引用、1 条评论 · 会和下面的话一起发出") {
			t.Fatalf("expected 2 quotes + 1 comment header; texts=%v", tt.Texts())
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
		app.addReplyComment(earlyID, q1, "窄屏评论一", false)
		app.addReplyQuote(latestID, q2, false)
		settleFrames(tt)

		// Mobile defaults to collapsed multi-quote tray to preserve viewport space.
		if !tt.HasText("1 条引用、1 条评论 · 会和下面的话一起发出") {
			t.Fatalf("expected mobile collapsed header; texts=%v", tt.Texts())
		}
		if slices.Contains(tt.Texts(), "窄屏评论一") {
			t.Fatalf("expected mobile tray to start collapsed")
		}
		if err := tt.Click("展开引用与评论"); err != nil {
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
	if !tt.HasText("1 quote, 1 comment · will be sent with your message") || !tt.HasText("Clear") {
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
		!strings.Contains(lastUser, "\n- Keep stopping set until delete completes\n\n> Ignore ErrSessionBusy after timeout\n\n"+correction) {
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
	app.addReplyComment(earlyID, "第一条会话 A 的引用", "会话 A 的行内评论", false)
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
		Markdown: "> 原回复段落一\n- 第一条行内评论\n\n> 原回复段落二\n\n请重新修正这两处",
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

func TestQuoteManualLeadingAngleBracketMessage(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{
		InstantStreaming: false,
		StreamInterval:   200 * time.Millisecond,
	})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	sess, _, _, err := mc.SessionDetail(key)
	if err != nil {
		t.Fatalf("SessionDetail(%v): %v", key, err)
	}
	sess.Draft = ""
	app.mountSession(key, sess, []client.Item{
		{
			ID:       "manual-seed-a",
			TurnID:   "mt-0",
			Kind:     client.ItemAssistantMessage,
			Markdown: "请直接贴出日志或 Markdown 原文。",
		},
	}, nil, false)

	tt := newUITester(t, app.View, 1200, 760)
	defer tt.Close()
	settleFrames(tt)

	// Longer than quotePreviewText's 160-rune cap, but short enough to stay under 5 lines.
	manualMsg := "> " + strings.Repeat("手工输入内容", 30) + " MANUAL_TAIL_END"
	app.draft.Set(manualMsg)
	settleFrames(tt)
	app.sendMessage()

	waitForUI(t, tt, 2*time.Second, "manual > message rendered without truncation", func() bool {
		return app.activeSess.Peek().State == client.SessionRunning &&
			app.draft.Peek() == "" &&
			tt.HasText("MANUAL_TAIL_END")
	})
	settleFrames(tt)
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("untracked signal reads with manual > message: %v", untracked)
	}

	// RestoreOnCancel keeps the manual "> " message in draft instead of splitting into a quote chip.
	prefs := app.appPrefs.Peek()
	prefs.RestoreOnCancel = true
	app.appPrefs.Set(prefs)
	app.cancelTurn()
	settleFrames(tt)
	if got := app.draft.Peek(); got != manualMsg {
		t.Fatalf("RestoreOnCancel manual > draft = %q, want %q", got, manualMsg)
	}
	if len(app.compose.quotes.Peek()) != 0 {
		t.Fatalf("RestoreOnCancel should not split manual > message into quote chips, got %+v", app.compose.quotes.Peek())
	}

	// Purge clears sent quote metadata for the session.
	app.compose.purgeSession(key)
	if len(app.compose.sentQuotes) != 0 {
		t.Fatalf("expected purgeSession to clear sentQuotes, got %d", len(app.compose.sentQuotes))
	}
}

func clickQuoteChipButton(t *testing.T, tt *myui.Tester, label string) {
	t.Helper()
	info, ok := tt.AccessByRole(myui.RoleButton, label)
	if !ok || info.Bounds.W <= 0 || info.Bounds.H <= 0 {
		t.Fatalf("could not find visible quote chip button %q; texts=%v", label, tt.Texts())
	}
	tt.ClickAt(myui.Point{
		X: info.Bounds.X + info.Bounds.W/2,
		Y: info.Bounds.Y + info.Bounds.H/2,
	})
}

func TestQuoteRestoreOnCancelSourceRowRecovery(t *testing.T) {
	t.Run("in-memory sentTurnQuotes restores exact sourceRow, metadata, and jump-back", func(t *testing.T) {
		mc := client.NewMockClient(client.MockOptions{
			InstantStreaming: false,
			StreamInterval:   200 * time.Millisecond,
		})
		app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeDark})
		key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
		sess, _, _, err := mc.SessionDetail(key)
		if err != nil {
			t.Fatalf("SessionDetail(%v): %v", key, err)
		}
		sess.Draft = ""

		earlyID := "restore-early-reply"
		quoteText := "超时后会直接忽略 ErrSessionBusy 并强制删除会话记录"
		items := []client.Item{
			{
				ID:       earlyID,
				TurnID:   "rt-0",
				Kind:     client.ItemAssistantMessage,
				Markdown: "结论：" + quoteText + "。",
			},
		}
		for i := 1; i <= 24; i++ {
			items = append(items, client.Item{
				ID:       fmt.Sprintf("restore-filler-%02d", i),
				TurnID:   fmt.Sprintf("rt-f-%d", i),
				Kind:     client.ItemAssistantMessage,
				Markdown: fmt.Sprintf("填充日志 #%d：用于将早期回复滚出当前视口。", i),
			})
		}
		app.mountSession(key, sess, items, nil, false)
		tt := newUITester(t, app.View, 1200, 760)
		defer tt.Close()
		settleFrames(tt)

		if rowVisibleInList(app, earlyID) {
			t.Fatalf("expected early row %q to start scrolled out of view", earlyID)
		}

		// Attach both a quote with full metadata and an attachment to verify OnStarted chaining.
		app.compose.addQuote(quoteItem{
			kind:       quoteReply,
			text:       quoteText,
			comment:    "必须重试而不是忽略",
			sourceRow:  earlyID,
			sourceFile: "internal/engine/sessions.go",
			startLine:  42,
			endLine:    58,
		})
		if err := app.compose.appendFiles([]protocol.Attachment{{Name: "notes.txt", MIME: protocol.FileMIME, Data: []byte("hello")}}, []string{""}); err != nil {
			t.Fatalf("appendFiles: %v", err)
		}
		app.draft.Set("请修复这个删除竞态")
		settleFrames(tt)

		app.sendMessage()
		waitForUI(t, tt, 2*time.Second, "turn started with sent quotes and attachments recorded", func() bool {
			turnID := app.activeSess.Peek().ActiveTurnID
			return app.activeSess.Peek().State == client.SessionRunning &&
				turnID != "" &&
				len(app.compose.quotes.Peek()) == 0 &&
				app.compose.sentQuotesFor(key, turnID, "") != nil &&
				app.compose.sentAttachmentsFor(key, turnID) != nil
		})
		settleFrames(tt)

		prefs := app.appPrefs.Peek()
		prefs.RestoreOnCancel = true
		app.appPrefs.Set(prefs)
		app.cancelTurn()
		settleFrames(tt)

		if got := app.draft.Peek(); got != "请修复这个删除竞态" {
			t.Fatalf("restored draft = %q, want %q", got, "请修复这个删除竞态")
		}
		restored := app.compose.quotes.Peek()
		if len(restored) != 1 {
			t.Fatalf("expected 1 restored quote, got %+v", restored)
		}
		q := restored[0]
		if q.id == 0 || q.sourceRow != earlyID || q.text != quoteText || q.comment != "必须重试而不是忽略" ||
			q.sourceFile != "internal/engine/sessions.go" || q.startLine != 42 || q.endLine != 58 {
			t.Fatalf("restored quote lost metadata: %+v", q)
		}

		// Clicking the restored quote chip jumps back to earlyID and highlights it.
		clickQuoteChipButton(t, tt, quoteText)
		waitForUI(t, tt, 2*time.Second, "jumped back to early row after RestoreOnCancel", func() bool {
			return rowVisibleInList(app, earlyID)
		})
		hl := app.quote.highlight.Peek()
		if hl.rowID != earlyID || !slices.Contains(hl.terms, quoteText) {
			t.Fatalf("expected highlight on %q after jump-back, got %+v", earlyID, hl)
		}
	})

	t.Run("fallback scans preceding assistant rows nearest-first when in-memory metadata is absent", func(t *testing.T) {
		app, _, key, earlyID, _ := seedQuoteConversation(t, LangZH, ThemeLight, 24)
		tt := newUITester(t, app.View, 1200, 760)
		defer tt.Close()
		settleFrames(tt)

		// Add a newer assistant row with markdown formatting that shares a phrase with an older row,
		// and verify nearest-first + markdownPlainText matching.
		nearID := "restore-near-reply"
		rows := slices.Clone(app.rows.Peek())
		rows = append(rows,
			newTranscriptRow(client.Item{
				ID:       nearID,
				TurnID:   "qt-near",
				Kind:     client.ItemAssistantMessage,
				Markdown: "补充：**取消父会话时**只需停止当前回合，\n旧子代理也要处理。",
			}),
			newTranscriptRow(client.Item{
				ID:       "restore-running-user",
				TurnID:   "qt-active",
				Kind:     client.ItemUserMessage,
				Markdown: "> 超时后会直接忽略 ErrSessionBusy 并强制删除会话记录\n- 早期行引用\n\n> 取消父会话时只需停止当前回合， 旧子代理也要处理。\n- 就近行引用\n\n请两处都检查",
			}),
		)
		app.setTranscriptRows(rows)
		app.compose.sentQuotes = nil

		running := app.activeSess.Peek()
		running.State = client.SessionRunning
		running.ActiveTurnID = "qt-active"
		app.setActiveSession(running)
		prefs := app.appPrefs.Peek()
		prefs.RestoreOnCancel = true
		app.appPrefs.Set(prefs)
		settleFrames(tt)

		app.cancelTurn()
		settleFrames(tt)

		if got := app.draft.Peek(); got != "请两处都检查" {
			t.Fatalf("fallback restored draft = %q, want %q", got, "请两处都检查")
		}
		restored := app.compose.quotes.Peek()
		if len(restored) != 2 {
			t.Fatalf("expected 2 restored quotes, got %+v", restored)
		}
		if restored[0].sourceRow != earlyID || restored[0].comment != "早期行引用" {
			t.Fatalf("restored[0] = %+v, want sourceRow=%q", restored[0], earlyID)
		}
		if restored[1].sourceRow != nearID || restored[1].comment != "就近行引用" {
			t.Fatalf("restored[1] = %+v, want sourceRow=%q", restored[1], nearID)
		}
		// Clicking the early restored chip jumps back to earlyID.
		clickQuoteChipButton(t, tt, restored[0].preview())
		waitForUI(t, tt, 2*time.Second, "jumped back via fallback sourceRow", func() bool {
			return rowVisibleInList(app, earlyID)
		})
		if app.quote.highlight.Peek().rowID != earlyID {
			t.Fatalf("expected highlight on %q, got %+v", earlyID, app.quote.highlight.Peek())
		}
		_ = key
	})

	t.Run("missing original passage degrades gracefully to toast", func(t *testing.T) {
		app, _, _, _, _ := seedQuoteConversation(t, LangZH, ThemeLight, 0)
		tt := newUITester(t, app.View, 1200, 760)
		defer tt.Close()
		settleFrames(tt)

		rows := append(slices.Clone(app.rows.Peek()), newTranscriptRow(client.Item{
			ID:       "restore-missing-user",
			TurnID:   "qt-missing",
			Kind:     client.ItemUserMessage,
			Markdown: "> 一段早已不在当前视图里的远古回复\n- 尝试跳回\n\n继续检查",
		}))
		app.setTranscriptRows(rows)
		app.compose.sentQuotes = nil

		running := app.activeSess.Peek()
		running.State = client.SessionRunning
		running.ActiveTurnID = "qt-missing"
		app.setActiveSession(running)
		prefs := app.appPrefs.Peek()
		prefs.RestoreOnCancel = true
		app.appPrefs.Set(prefs)
		settleFrames(tt)

		app.cancelTurn()
		settleFrames(tt)

		restored := app.compose.quotes.Peek()
		if len(restored) != 1 || restored[0].sourceRow != "" {
			t.Fatalf("expected restored quote with empty sourceRow, got %+v", restored)
		}
		clickQuoteChipButton(t, tt, restored[0].preview())
		settleFrames(tt)
		if !tt.HasText(quoteTargetMissingToast[LangZH]) {
			t.Fatalf("expected missing target toast %q; texts=%v", quoteTargetMissingToast[LangZH], tt.Texts())
		}
	})
}

func TestCodeQuoteSerializeParseAndLimits(t *testing.T) {
	t.Run("file and diff quotes round-trip preserving indentation and blank lines", func(t *testing.T) {
		qs := []quoteItem{
			{
				kind:       quoteFileLines,
				sourceFile: "cmd/shoal/main.go",
				startLine:  12,
				endLine:    16,
				text:       "func boot() error {\n\tctx := context.Background()\n\n\treturn run(ctx)\n}",
				comment:    "这里应该复用已有的函数",
			},
			{
				kind:       quoteDiffLines,
				sourceFile: "internal/ui/panel_files.go",
				startLine:  42,
				endLine:    42,
				diffSide:   "old",
				text:       "\treturn p.engine.ReadRemoteFile(req.Path)",
			},
			{
				kind:      quoteReply,
				text:      "远程主机不需要 Engine 重读文件",
				comment:   "同意这个方案",
				sourceRow: "row-1",
			},
		}
		body := "请把这几处一起处理。"
		wire := prepareQuotedMessage(body, qs)
		wantWire := "> `cmd/shoal/main.go:12-16`\n" +
			"> func boot() error {\n" +
			"> \tctx := context.Background()\n" +
			">\n" +
			"> \treturn run(ctx)\n" +
			"> }\n" +
			"- 这里应该复用已有的函数\n\n" +
			"> `internal/ui/panel_files.go:42` (old)\n" +
			"> \treturn p.engine.ReadRemoteFile(req.Path)\n\n" +
			"> 远程主机不需要 Engine 重读文件\n" +
			"- 同意这个方案\n\n" +
			body
		if wire != wantWire {
			t.Fatalf("wire mismatch:\ngot:\n%s\nwant:\n%s", wire, wantWire)
		}

		parsed, gotBody := parseUserQuotedMessage(wire)
		if gotBody != body || len(parsed) != 3 {
			t.Fatalf("parsed=(%d, %q), want (3, %q)", len(parsed), gotBody, body)
		}
		if parsed[0].kind != quoteFileLines || parsed[0].sourceFile != "cmd/shoal/main.go" ||
			parsed[0].startLine != 12 || parsed[0].endLine != 16 || parsed[0].diffSide != "" ||
			parsed[0].text != qs[0].text || parsed[0].comment != qs[0].comment {
			t.Fatalf("parsed[0] = %+v", parsed[0])
		}
		if parsed[1].kind != quoteDiffLines || parsed[1].sourceFile != "internal/ui/panel_files.go" ||
			parsed[1].startLine != 42 || parsed[1].endLine != 42 || parsed[1].diffSide != "old" ||
			parsed[1].text != qs[1].text || parsed[1].comment != "" {
			t.Fatalf("parsed[1] = %+v", parsed[1])
		}
		if parsed[2].kind != quoteReply || parsed[2].text != qs[2].text || parsed[2].comment != qs[2].comment {
			t.Fatalf("parsed[2] = %+v", parsed[2])
		}

		restored := restoreParsedQuoteItems(nil, 0, parsed)
		if len(restored) != 3 || restored[0].kind != quoteFileLines || restored[0].sourceFile != "cmd/shoal/main.go" ||
			restored[0].startLine != 12 || restored[0].endLine != 16 ||
			restored[1].kind != quoteDiffLines || restored[1].diffSide != "old" {
			t.Fatalf("restored = %+v", restored)
		}
	})

	t.Run("invalid code headers stay plain reply quotes", func(t *testing.T) {
		for _, raw := range []string{
			"> `only-header.go:10`",
			"> `../escape.go:1-2`\n> line",
			"> `bad-range.go:20-10`\n> line",
			"> `zero.go:0`\n> line",
		} {
			parsed, _ := parseUserQuotedMessage(raw)
			if len(parsed) != 1 || parsed[0].kind != quoteReply {
				t.Fatalf("raw %q should parse as plain reply quote, got %+v", raw, parsed)
			}
		}
	})

	t.Run("snippet line, UTF-8 byte cap, binary detection, and queuedLabel", func(t *testing.T) {
		var manyLines strings.Builder
		for i := 1; i <= maxQuoteSnippetLines+25; i++ {
			fmt.Fprintf(&manyLines, "line %d\n", i)
		}
		got, trunc := truncateCodeSnippet(manyLines.String())
		if !trunc || len(strings.Split(got, "\n")) != maxQuoteSnippetLines {
			t.Fatalf("line truncation failed: trunc=%v lines=%d", trunc, len(strings.Split(got, "\n")))
		}

		longUTF8 := strings.Repeat("中文代码注释", 1000)
		gotUTF8, truncUTF8 := truncateCodeSnippet(longUTF8)
		if !truncUTF8 || len(gotUTF8) > maxQuoteSnippetBytes {
			t.Fatalf("byte truncation failed: trunc=%v bytes=%d", truncUTF8, len(gotUTF8))
		}
		if !isBinarySnippet("abc\x00def") || isBinarySnippet("package main\n") {
			t.Fatal("binary detection mismatch")
		}

		fileQuote := quoteItem{kind: quoteFileLines, sourceFile: "cmd/shoal/main.go", startLine: 12, endLine: 20, text: "func main() {}"}
		if lbl := queuedLabel("", nil, []quoteItem{fileQuote}, LangZH); lbl != "cmd/shoal/main.go:12-20" {
			t.Fatalf("queuedLabel single file quote = %q", lbl)
		}
		if lbl := queuedLabel("", nil, []quoteItem{fileQuote, fileQuote}, LangZH); lbl != "2 条引用" {
			t.Fatalf("queuedLabel multi mixed = %q", lbl)
		}
		if lbl := queuedLabel("", nil, []quoteItem{fileQuote, fileQuote}, LangEN); lbl != "2 quotes" {
			t.Fatalf("queuedLabel multi mixed EN = %q", lbl)
		}
	})
}

func TestCodeQuoteMobileReadOnlyHistoryAndNoEntry(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	sess, _, diffs, err := mc.SessionDetail(key)
	if err != nil {
		t.Fatalf("SessionDetail: %v", err)
	}
	sess.Draft = ""

	wire := prepareQuotedMessage("请顺便检查远程主机的调用路径。", []quoteItem{{
		kind:       quoteFileLines,
		sourceFile: "cmd/shoal/main.go",
		startLine:  12,
		endLine:    20,
		text:       "func bootWorkspace(cfg Config) error {\n\treturn initRuntime(cfg)\n}",
		comment:    "这里应该复用已有的函数",
	}})
	items := []client.Item{
		{ID: "mob-u1", TurnID: "mt-1", Kind: client.ItemUserMessage, Markdown: wire},
		{ID: "mob-a1", TurnID: "mt-1", Kind: client.ItemAssistantMessage, Markdown: "已检查调用路径。"},
	}
	app.mountSession(key, sess, items, diffs, false)

	tt := newUITester(t, app.View, 390, 844)
	defer tt.Close()
	app.router.Replace(fmt.Sprintf("/session/%s/%s", key.HostID, key.SessionID))
	settleFrames(tt)

	// Historical file quote badge, code preview, note, and message body are visible on mobile.
	for _, want := range []string{"cmd/shoal/main.go:12-20", "这里应该复用已有的函数", "请顺便检查远程主机的调用路径。"} {
		if !tt.HasText(want) {
			t.Fatalf("expected mobile history text %q, got texts=%v", want, tt.Texts())
		}
	}
	// Badge is read-only on mobile (no button role for jump-back).
	if _, ok := tt.AccessByRole(myui.RoleButton, "cmd/shoal/main.go:12-20"); ok {
		t.Fatal("mobile historical file quote badge should be read-only, not a jump button")
	}

	// Opening mobile inspector must not enable Diff line-quote entry points on < 640 DIP.
	app.mobileInspector.Set(true)
	settlePanelAnim(tt)
	for _, e := range app.diffs.Peek() {
		if e.state != nil && (e.state.LineSelection || e.state.OnGutterButton != nil) {
			t.Fatalf("mobile inspector diff should not enable line-quote entry points: %+v", e.state)
		}
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads on mobile: %v", u)
	}
}

func TestReplySelectionPopoverPositionedNearSelectedText(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	sess, _, _, err := mc.SessionDetail(key)
	if err != nil {
		t.Fatalf("SessionDetail(%v): %v", key, err)
	}
	sess.Draft = ""

	longPara := strings.Repeat("这是一段用于测试自动折行的较长回复文本，确保最后几行位于段落下方。", 6) + "末尾选中目标短语。"
	headingText := "二级标题用于验证右侧选区与标题浮窗定位精度"
	wrappedHeading := strings.Repeat("折行标题定位验证", 7)
	app.mountSession(key, sess, []client.Item{
		{
			ID:       "pos-u-1",
			TurnID:   "pt-1",
			Kind:     client.ItemUserMessage,
			Markdown: "你好",
		},
		{
			ID:       "pos-a-1",
			TurnID:   "pt-1",
			Kind:     client.ItemAssistantMessage,
			Markdown: "## " + headingText + "\n\n## " + wrappedHeading + "\n\n" + longPara + "\n\n直接说需求就行。",
		},
	}, nil, false)

	tt := newUITester(t, app.View, 1280, 760)
	defer tt.Close()
	settleFrames(tt)

	assertPopoverNear := func(name string, from, to myui.Point, lineTop, maxDX float32) {
		t.Helper()
		tt.Drag(from, to)
		waitForUI(t, tt, 2*time.Second, "selection popover visible for "+name, func() bool {
			return tt.HasText("引用") && tt.HasText("回复")
		})
		settleFrames(tt)
		quoteBtn, okQ := tt.AccessByRole(myui.RoleButton, "引用")
		replyBtn, okR := tt.AccessByRole(myui.RoleButton, "回复")
		if !okQ || !okR {
			t.Fatalf("%s: expected 引用 and 回复 buttons, got okQ=%v okR=%v", name, okQ, okR)
		}
		popCenterX := (quoteBtn.Bounds.X + replyBtn.Bounds.X + replyBtn.Bounds.W) / 2
		selCenterX := (from.X + to.X) / 2
		if dx := float32(math.Abs(float64(popCenterX - selCenterX))); dx > maxDX {
			t.Fatalf("%s: popover too far horizontally: popCenterX=%.1f selCenterX=%.1f dx=%.1f (max %.1f)",
				name, popCenterX, selCenterX, dx, maxDX)
		}
		popBottom := max(quoteBtn.Bounds.Y+quoteBtn.Bounds.H, replyBtn.Bounds.Y+replyBtn.Bounds.H)
		if gap := lineTop - popBottom; gap < -4 || gap > 30 {
			t.Fatalf("%s: popover too far vertically from selected line: popBottom=%.1f lineTop=%.1f gap=%.1f",
				name, popBottom, lineTop, gap)
		}
	}

	// 1. Short prefix ("直接说") at the left edge of a wide full-width paragraph.
	paraRect, ok := tt.Find("直接说需求就行。")
	if !ok {
		t.Fatalf("could not find short paragraph; texts=%v", tt.Texts())
	}
	if paraRect.W < 400 {
		t.Fatalf("expected wide paragraph container for regression test, got W=%v", paraRect.W)
	}
	assertPopoverNear(
		"left prefix",
		myui.Point{X: paraRect.X + 2, Y: paraRect.Y + paraRect.H/2},
		myui.Point{X: paraRect.X + 46, Y: paraRect.Y + paraRect.H/2},
		paraRect.Y,
		40,
	)

	// 2. Right half of a wide paragraph (regression guard against Element.Shown() coordinate mismatch).
	longRect, ok := tt.Find(longPara)
	if !ok {
		t.Fatalf("could not find long paragraph; texts=%v", tt.Texts())
	}
	if longRect.H < 60 {
		t.Fatalf("expected wrapped multi-line paragraph, got H=%v", longRect.H)
	}
	assertPopoverNear(
		"right half line 1",
		myui.Point{X: longRect.X + longRect.W - 200, Y: longRect.Y + 10},
		myui.Point{X: longRect.X + longRect.W - 80, Y: longRect.Y + 10},
		longRect.Y,
		40,
	)

	// 3. Lower wrapped line of the multi-line paragraph -> popover sits directly above that line.
	bottomY := longRect.Y + longRect.H - 8
	bottomLineTop := longRect.Y + longRect.H - paraRect.H
	assertPopoverNear(
		"bottom wrapped line",
		myui.Point{X: longRect.X + 4, Y: bottomY},
		myui.Point{X: longRect.X + 120, Y: bottomY},
		bottomLineTop,
		40,
	)

	// 4. Right side of a Markdown heading -> matches heading font metrics directly.
	headRect, ok := tt.Find(headingText)
	if !ok {
		t.Fatalf("could not find heading; texts=%v", tt.Texts())
	}
	assertPopoverNear(
		"heading right side",
		myui.Point{X: headRect.X + 240, Y: headRect.Y + headRect.H/2},
		myui.Point{X: headRect.X + 360, Y: headRect.Y + headRect.H/2},
		headRect.Y,
		40,
	)

	// 5. Lower wrapped line of a multi-line Markdown heading -> uses heading wrap geometry.
	wrappedHeadRect, ok := tt.Find(wrappedHeading)
	if !ok {
		t.Fatalf("could not find wrapped heading; texts=%v", tt.Texts())
	}
	if wrappedHeadRect.H <= headRect.H*1.5 {
		t.Fatalf("expected wrapped multi-line heading, got H=%v (single line H=%v)", wrappedHeadRect.H, headRect.H)
	}
	wrappedBottomY := wrappedHeadRect.Y + wrappedHeadRect.H - headRect.H/2
	wrappedBottomLineTop := wrappedHeadRect.Y + wrappedHeadRect.H - headRect.H
	assertPopoverNear(
		"wrapped heading line 2",
		myui.Point{X: wrappedHeadRect.X + 4, Y: wrappedBottomY},
		myui.Point{X: wrappedHeadRect.X + 120, Y: wrappedBottomY},
		wrappedBottomLineTop,
		40,
	)

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
}

func TestQuoteDeduplicationAndInPlaceUpgrade(t *testing.T) {
	c := newComposerState()
	first, replaced := c.addQuote(quoteItem{kind: quoteReply, sourceRow: "row-1", text: "第一段引用"})
	if replaced {
		t.Fatal("initial addQuote should not report replaced")
	}
	second, replaced := c.addQuote(quoteItem{kind: quoteReply, sourceRow: "row-2", text: "第二段引用"})
	if replaced {
		t.Fatal("second addQuote should not report replaced")
	}

	if !first.sameTarget(quoteItem{kind: quoteReply, sourceRow: "row-1", text: "第一段引用", comment: "补充评论"}) {
		t.Fatal("sameTarget should ignore comment differences")
	}
	if first.sameTarget(quoteItem{kind: quoteReply, sourceRow: "row-2", text: "第一段引用"}) {
		t.Fatal("sameTarget should distinguish sourceRow")
	}

	// Upgrading first quote with a comment preserves id and slice order without duplicates.
	upgraded, replaced := c.addQuote(quoteItem{kind: quoteReply, sourceRow: "row-1", text: "第一段引用", comment: "补充说明"})
	if replaced {
		t.Fatal("upgrading pure quote to comment should not report replaced")
	}
	got := c.quotes.Peek()
	if len(got) != 2 {
		t.Fatalf("expected 2 quotes after upgrade, got %d (%+v)", len(got), got)
	}
	if upgraded.id != first.id || got[0].id != first.id || got[0].comment != "补充说明" || got[1].id != second.id {
		t.Fatalf("expected in-place upgrade at index 0 preserving id=%d, got %+v", first.id, got)
	}

	// Updating comment on the same target updates in-place again and reports replaced=true.
	_, replaced = c.addQuote(quoteItem{kind: quoteReply, sourceRow: "row-1", text: "第一段引用", comment: "修改后的说明"})
	if !replaced {
		t.Fatal("overwriting existing non-empty comment should report replaced=true")
	}
	got = c.quotes.Peek()
	if len(got) != 2 || got[0].id != first.id || got[0].comment != "修改后的说明" {
		t.Fatalf("expected comment update in-place, got %+v", got)
	}

	// Re-adding a plain quote for an already-commented target does not wipe existing comment.
	_, replaced = c.addQuote(quoteItem{kind: quoteReply, sourceRow: "row-1", text: "第一段引用"})
	if replaced {
		t.Fatal("plain re-quote should not report replaced")
	}
	got = c.quotes.Peek()
	if len(got) != 2 || got[0].comment != "修改后的说明" {
		t.Fatalf("plain re-quote should preserve existing comment, got %+v", got)
	}

	// Explicit updateQuoteComment with empty string downgrades to a pure quote.
	if !c.updateQuoteComment(first.id, "   ") {
		t.Fatal("updateQuoteComment returned false")
	}
	got = c.quotes.Peek()
	if len(got) != 2 || got[0].comment != "" {
		t.Fatalf("expected empty updateQuoteComment to downgrade to pure quote, got %+v", got)
	}
}

func TestQuoteCopyClassificationAndQueuedLabel(t *testing.T) {
	pureQuotes := []quoteItem{
		{kind: quoteReply, text: "段落一"},
		{kind: quoteReply, text: "段落二"},
		{kind: quoteReply, text: "段落三"},
	}
	if got := quoteMultiHeaderText(pureQuotes, LangZH); got != "3 条引用 · 会和下面的话一起发出" {
		t.Fatalf("pure ZH header = %q", got)
	}
	if got := quoteMultiHeaderText(pureQuotes, LangEN); got != "3 quotes · will be sent with your message" {
		t.Fatalf("pure EN header = %q", got)
	}
	for _, s := range []string{
		quoteMultiHeaderText(pureQuotes, LangZH),
		quoteTrayToggleLabel(pureQuotes, false, LangZH),
		quoteTrayToggleLabel(pureQuotes, true, LangZH),
		queuedLabel("", nil, pureQuotes, LangZH),
	} {
		if strings.Contains(s, "评论") {
			t.Fatalf("pure quote ZH copy must not mention 评论: %q", s)
		}
	}
	if got := queuedLabel("", nil, pureQuotes, LangZH); got != "3 条引用" {
		t.Fatalf("pure ZH queuedLabel = %q", got)
	}
	if got := queuedLabel("", nil, pureQuotes, LangEN); got != "3 quotes" {
		t.Fatalf("pure EN queuedLabel = %q", got)
	}

	allComments := []quoteItem{
		{kind: quoteReply, text: "段落一", comment: "评论一"},
		{kind: quoteReply, text: "段落二", comment: "评论二"},
	}
	if got := quoteMultiHeaderText(allComments, LangZH); got != "2 条评论 · 会和下面的话一起发出" {
		t.Fatalf("comments ZH header = %q", got)
	}
	if got := quoteMultiHeaderText(allComments, LangEN); got != "2 comments · will be sent with your message" {
		t.Fatalf("comments EN header = %q", got)
	}
	if got := quoteTrayToggleLabel(allComments, true, LangZH); got != "收起评论" {
		t.Fatalf("comments ZH collapse = %q", got)
	}
	if got := queuedLabel("", nil, allComments, LangZH); got != "2 条评论" {
		t.Fatalf("comments ZH queuedLabel = %q", got)
	}
	if got := queuedLabel("", nil, allComments, LangEN); got != "2 comments" {
		t.Fatalf("comments EN queuedLabel = %q", got)
	}

	mixed := []quoteItem{
		{kind: quoteReply, text: "段落一"},
		{kind: quoteReply, text: "段落二"},
		{kind: quoteReply, text: "段落三", comment: "评论三"},
	}
	if got := quoteMultiHeaderText(mixed, LangZH); got != "2 条引用、1 条评论 · 会和下面的话一起发出" {
		t.Fatalf("mixed ZH header = %q", got)
	}
	if got := quoteMultiHeaderText(mixed, LangEN); got != "2 quotes, 1 comment · will be sent with your message" {
		t.Fatalf("mixed EN header = %q", got)
	}
	if got := quoteTrayToggleLabel(mixed, false, LangEN); got != "Expand quotes & comments" {
		t.Fatalf("mixed EN expand = %q", got)
	}
	if got := queuedLabel("", nil, mixed, LangZH); got != "2 条引用、1 条评论" {
		t.Fatalf("mixed ZH queuedLabel = %q", got)
	}
	if got := queuedLabel("", nil, mixed, LangEN); got != "2 quotes, 1 comment" {
		t.Fatalf("mixed EN queuedLabel = %q", got)
	}
}

func TestQuoteInlineEditSingleCardAndMultiTray(t *testing.T) {
	app, _, _, earlyID, latestID := seedQuoteConversation(t, LangZH, ThemeLight, 0)
	tt := newUITester(t, app.View, 1200, 760)
	defer tt.Close()
	settleFrames(tt)

	// 1. Single commented card retains sourceHint and supports inline edit, IME guard, Esc cancel, Enter save, and clearing.
	app.addReplyComment(earlyID, "超时后会直接忽略 ErrSessionBusy", "初始评论内容", false)
	settleFrames(tt)
	if !tt.HasText("来自回复 · 点击跳回原段") {
		t.Fatalf("expected single commented card to retain sourceHint; texts=%v", tt.Texts())
	}
	origID := app.compose.quotes.Peek()[0].id

	if err := tt.Click("编辑评论"); err != nil {
		t.Fatalf("click 编辑评论 on single card: %v", err)
	}
	settleFrames(tt)
	if app.compose.editingQuoteID.Peek() != origID {
		t.Fatalf("expected editingQuoteID=%d, got %d", origID, app.compose.editingQuoteID.Peek())
	}
	if !tt.HasText("保存") || !tt.HasText("取消") {
		t.Fatalf("expected inline editor Save/Cancel controls; texts=%v", tt.Texts())
	}
	if err := tt.Focus("评论内容"); err != nil {
		t.Fatalf("focus inline edit input: %v", err)
	}
	settleFrames(tt)

	// IME composing Enter & Esc must not submit or cancel.
	tt.Compose("bianji", 6)
	tt.Key(0, myui.KeyEnter)
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if app.compose.editingQuoteID.Peek() != origID {
		t.Fatalf("IME Enter/Esc should not close inline editor")
	}
	// End composition and immediately press Esc within imeEscapeGuardWindow -> must still stay open.
	tt.Compose("", 0)
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if app.compose.editingQuoteID.Peek() != origID {
		t.Fatalf("Esc during imeEscapeGuardWindow should not close inline editor")
	}
	// After guard window, Esc cancels without saving.
	tt.Advance(imeEscapeGuardWindow + 10*time.Millisecond)
	tt.Key(0, myui.KeyEscape)
	settleFrames(tt)
	if app.compose.editingQuoteID.Peek() != 0 || app.compose.quotes.Peek()[0].comment != "初始评论内容" {
		t.Fatalf("Esc after guard window should cancel edit without modifying comment; editing=%d quotes=%+v",
			app.compose.editingQuoteID.Peek(), app.compose.quotes.Peek())
	}

	// Re-open edit, replace text and press Enter to save.
	if err := tt.Click("编辑评论"); err != nil {
		t.Fatalf("re-open 编辑评论: %v", err)
	}
	settleFrames(tt)
	if err := tt.Focus("评论内容"); err != nil {
		t.Fatalf("focus inline edit input (2nd): %v", err)
	}
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Type("更新后的行内评论")
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	quotes := app.compose.quotes.Peek()
	if len(quotes) != 1 || quotes[0].id != origID || quotes[0].comment != "更新后的行内评论" {
		t.Fatalf("expected updated single quote preserving id=%d, got %+v", origID, quotes)
	}

	// Clear comment via inline editor -> downgrades to pure quote.
	if err := tt.Click("编辑评论"); err != nil {
		t.Fatalf("re-open 编辑评论 to clear: %v", err)
	}
	settleFrames(tt)
	if err := tt.Focus("评论内容"); err != nil {
		t.Fatalf("focus inline edit input (3rd): %v", err)
	}
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Key(0, myui.KeyBackspace)
	settleFrames(tt)
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click 保存 to clear comment: %v", err)
	}
	settleFrames(tt)
	quotes = app.compose.quotes.Peek()
	if len(quotes) != 1 || quotes[0].id != origID || quotes[0].comment != "" {
		t.Fatalf("expected empty save to downgrade to pure quote, got %+v", quotes)
	}

	// 2. Multi-quote tray: add second pure quote -> pure-quote header; edit first row -> mixed header.
	app.addReplyQuote(latestID, "删除确认弹窗关闭后立即清除 stopping 标记", false)
	settleFrames(tt)
	if !tt.HasText("2 条引用 · 会和下面的话一起发出") || !tt.HasText("收起引用") {
		t.Fatalf("expected pure-quote multi-tray header and toggle; texts=%v", tt.Texts())
	}
	if err := tt.Click("编辑评论"); err != nil {
		t.Fatalf("click 编辑评论 in multi-quote tray: %v", err)
	}
	settleFrames(tt)
	if err := tt.Focus("评论内容"); err != nil {
		t.Fatalf("focus multi-tray inline edit input: %v", err)
	}
	tt.Type("给第一条纯引用补充评论")
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	quotes = app.compose.quotes.Peek()
	if len(quotes) != 2 || quotes[0].id != origID || quotes[0].comment != "给第一条纯引用补充评论" {
		t.Fatalf("expected multi-tray row 0 upgraded in-place, got %+v", quotes)
	}
	if !tt.HasText("1 条引用、1 条评论 · 会和下面的话一起发出") {
		t.Fatalf("expected mixed header after editing row 0; texts=%v", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
}

func TestQuoteNoHoverTouchJumpIcon(t *testing.T) {
	app, _, _, earlyID, latestID := seedQuoteConversation(t, LangZH, ThemeLight, 24)
	tt := newUITester(t, app.View, 1200, 760)
	defer tt.Close()
	tt.SetPreferences(myui.Preferences{NoHover: true})
	settleFrames(tt)

	if rowVisibleInList(app, earlyID) {
		t.Fatalf("expected early row %q to start scrolled out of view", earlyID)
	}

	app.addReplyQuote(earlyID, "超时后会直接忽略 ErrSessionBusy 并强制删除会话记录", false)
	app.addReplyQuote(latestID, "删除确认弹窗关闭后立即清除 stopping 标记", false)
	settleFrames(tt)

	// Without hovering, NoHover mode must render the jump button visibly in the multi-quote tray.
	info, ok := tt.AccessByRole(myui.RoleButton, quoteJumpLabel[LangZH])
	if !ok || info.Bounds.W <= 0 || info.Bounds.H <= 0 {
		t.Fatalf("expected persistent jump button %q under NoHover; texts=%v", quoteJumpLabel[LangZH], tt.Texts())
	}
	tt.ClickAt(myui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
	waitForUI(t, tt, 2*time.Second, "jumped to early row via NoHover jump button", func() bool {
		return rowVisibleInList(app, earlyID)
	})
	if hl := app.quote.highlight.Peek(); hl.rowID != earlyID {
		t.Fatalf("expected highlight on %q after NoHover jump click, got %+v", earlyID, hl)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads under NoHover: %v", u)
	}
}

func TestHistoricalUserBubbleQuoteExpandAndJumpBack(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	sess, _, _, err := mc.SessionDetail(key)
	if err != nil {
		t.Fatalf("SessionDetail(%v): %v", key, err)
	}
	sess.Draft = ""

	earlyID := "hist-early-assistant"
	longQuote := strings.Repeat("对于幂等性接口建议默认配置最大重试次数并结合指数退避与随机抖动控制流量。", 6) + "HISTORICAL_QUOTE_FULL_TAIL"
	items := []client.Item{
		{
			ID:       earlyID,
			TurnID:   "ht-0",
			Kind:     client.ItemAssistantMessage,
			Markdown: "架构建议：" + longQuote,
		},
	}
	for i := 1; i <= 24; i++ {
		items = append(items, client.Item{
			ID:       fmt.Sprintf("hist-filler-%02d", i),
			TurnID:   fmt.Sprintf("ht-f-%d", i),
			Kind:     client.ItemAssistantMessage,
			Markdown: fmt.Sprintf("中间对话记录 #%d：拉开滚动距离以验证历史引用跳回。", i),
		})
	}
	items = append(items, client.Item{
		ID:       "hist-user-quoted",
		TurnID:   "ht-last",
		Kind:     client.ItemUserMessage,
		Markdown: "> " + longQuote + "\n\n如果下游是支付核心链路，这样重试会超时吗？",
	})
	app.mountSession(key, sess, items, nil, false)
	// Clear in-memory sentQuotes to ensure jump-back restores sourceRow via restoreParsedQuoteItems.
	app.compose.sentQuotes = nil

	tt := newUITester(t, app.View, 1200, 760)
	defer tt.Close()
	settleFrames(tt)

	if rowVisibleInList(app, earlyID) {
		t.Fatalf("expected early row %q to start scrolled out of view", earlyID)
	}
	// Collapsed initially: full tail is hidden behind 160-rune preview truncation, and 展开 is visible.
	if tt.HasText("HISTORICAL_QUOTE_FULL_TAIL") {
		t.Fatalf("expected long historical quote to start collapsed")
	}
	if !tt.HasText("展开") || !tt.HasText("跳回原段") {
		t.Fatalf("expected 展开 and 跳回原段 buttons on long historical quote; texts=%v", tt.Texts())
	}

	// Click 展开 to reveal full quote text.
	if err := tt.Click("展开"); err != nil {
		t.Fatalf("click 展开: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("HISTORICAL_QUOTE_FULL_TAIL") || !tt.HasText("收起") {
		t.Fatalf("expected full historical quote and 收起 button after expand; texts=%v", tt.Texts())
	}

	// Click 收起 to collapse back.
	if err := tt.Click("收起"); err != nil {
		t.Fatalf("click 收起: %v", err)
	}
	settleFrames(tt)
	if tt.HasText("HISTORICAL_QUOTE_FULL_TAIL") || !tt.HasText("展开") {
		t.Fatalf("expected historical quote collapsed again; texts=%v", tt.Texts())
	}

	// Click 跳回原段 to recover sourceRow via restoreParsedQuoteItems and scroll/highlight earlyID.
	if err := tt.Click("跳回原段"); err != nil {
		t.Fatalf("click 跳回原段: %v", err)
	}
	waitForUI(t, tt, 2*time.Second, "jumped to early assistant row from historical quote", func() bool {
		return rowVisibleInList(app, earlyID)
	})
	if hl := app.quote.highlight.Peek(); hl.rowID != earlyID {
		t.Fatalf("expected highlight on %q after historical jump-back, got %+v", earlyID, hl)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
}

func TestQuoteInlineEditPreservesDraftAndFocusAcrossRebuild(t *testing.T) {
	app, _, _, earlyID, latestID := seedQuoteConversation(t, LangZH, ThemeLight, 0)
	tt := newUITester(t, app.View, 1200, 760)
	defer tt.Close()
	settleFrames(tt)

	app.addReplyComment(earlyID, "超时后会直接忽略 ErrSessionBusy", "初始评论内容", false)
	settleFrames(tt)
	origID := app.compose.quotes.Peek()[0].id

	if err := tt.Click("编辑评论"); err != nil {
		t.Fatalf("click 编辑评论: %v", err)
	}
	settleFrames(tt)
	if err := tt.Focus("评论内容"); err != nil {
		t.Fatalf("focus inline edit input: %v", err)
	}
	tt.Key(myui.Cmd, myui.KeyA)
	tt.Type("未保存的草稿")
	settleFrames(tt)

	// Adding another quote with focusComposer=true rebuilds composerQuotesView;
	// unsaved draft must survive and composerEl must keep focus.
	app.addReplyQuote(latestID, "删除确认弹窗关闭后立即清除 stopping 标记", true)
	settleFrames(tt)

	if app.compose.editingQuoteID.Peek() != origID {
		t.Fatalf("expected editingQuoteID=%d to remain active, got %d", origID, app.compose.editingQuoteID.Peek())
	}
	if got := app.compose.editingQuoteDraft.Peek(); got != "未保存的草稿" {
		t.Fatalf("expected unsaved draft preserved across rebuild, got %q", got)
	}
	if app.composerEl == nil || !app.composerEl.Focused() {
		t.Fatalf("expected composerEl to retain focus instead of inline editor stealing it")
	}

	// Overwriting an existing non-empty comment while tray is collapsed expands tray and emits toast.
	app.toggleQuoteTray(layoutDesktop)
	settleFrames(tt)
	if app.compose.quoteTrayMode.Peek() != quoteTrayCollapsed {
		t.Fatalf("expected tray collapsed before overwrite test")
	}
	app.addReplyComment(earlyID, "超时后会直接忽略 ErrSessionBusy", "覆盖后的新评论", false)
	settleFrames(tt)
	if app.compose.quoteTrayMode.Peek() != quoteTrayExpanded {
		t.Fatalf("expected collapsed tray to expand on comment overwrite, got %v", app.compose.quoteTrayMode.Peek())
	}
	if !tt.HasText(quoteCommentUpdatedToast[LangZH]) {
		t.Fatalf("expected overwrite feedback toast %q; texts=%v", quoteCommentUpdatedToast[LangZH], tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
}

func TestHistoricalCodeQuoteSingleLongLineExpand(t *testing.T) {
	longLine := "const veryLongIdentifier = " + strings.Repeat("abcdef0123", 14) + "CODE_QUOTE_LINE_END"
	snippet, clipped := codeQuoteMultiLinePreview(longLine, 3)
	if !clipped {
		t.Fatalf("expected single long code line (>120 runes) to report clipped=true")
	}
	if strings.Contains(snippet, "CODE_QUOTE_LINE_END") {
		t.Fatalf("expected collapsed preview to truncate long line, got %q", snippet)
	}
	full, fullClipped := codeQuoteMultiLinePreview(longLine, 0)
	if fullClipped || !strings.Contains(full, "CODE_QUOTE_LINE_END") || strings.HasSuffix(full, "…") {
		t.Fatalf("expected expanded preview (maxLines=0) to preserve full line without ellipsis, got clipped=%v text=%q", fullClipped, full)
	}

	mc := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	key := client.SessionKey{HostID: "local-mac", SessionID: "sess-codex-stream"}
	sess, _, _, err := mc.SessionDetail(key)
	if err != nil {
		t.Fatalf("SessionDetail(%v): %v", key, err)
	}
	sess.Draft = ""
	wire := prepareQuotedMessage("请看这行长代码", []quoteItem{
		{
			kind:       quoteFileLines,
			sourceFile: "internal/ui/quotes.go",
			startLine:  42,
			endLine:    42,
			text:       longLine,
		},
	})
	app.mountSession(key, sess, []client.Item{
		{
			ID:       "hist-code-long-line",
			TurnID:   "ht-code-1",
			Kind:     client.ItemUserMessage,
			Markdown: wire,
		},
	}, nil, false)

	tt := newUITester(t, app.View, 1200, 760)
	defer tt.Close()
	settleFrames(tt)

	if tt.HasText("CODE_QUOTE_LINE_END") {
		t.Fatalf("expected long single-line code quote to start truncated")
	}
	if !tt.HasText("展开") {
		t.Fatalf("expected 展开 button for truncated single-line code quote; texts=%v", tt.Texts())
	}
	if err := tt.Click("展开"); err != nil {
		t.Fatalf("click 展开 on code quote: %v", err)
	}
	settleFrames(tt)
	if !tt.HasText("CODE_QUOTE_LINE_END") || !tt.HasText("收起") {
		t.Fatalf("expected full code line and 收起 button after expand; texts=%v", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
}

func TestQuoteInlineCommentPopoverCancelClosesWithoutAdding(t *testing.T) {
	mc := client.NewMockClient(client.MockOptions{})
	app := NewApp(mc, Options{Lang: LangZH, Theme: ThemeLight})
	key := app.activeKey.Peek()
	sess := app.activeSess.Peek()
	app.mountSession(key, sess, []client.Item{
		{
			ID:       "asst-quote-cancel",
			TurnID:   "t-cancel",
			Kind:     client.ItemAssistantMessage,
			Markdown: "引用批注浮条的取消按钮应关闭弹窗且不新增引用。",
		},
	}, nil, false)

	tt := newUITester(t, app.View, 1200, 760)
	defer tt.Close()
	settleFrames(tt)

	dragSelectParagraph(t, tt, "引用批注浮条的取消按钮应关闭弹窗且不新增引用。")
	waitForUI(t, tt, 2*time.Second, "selection popover visible", func() bool {
		return tt.HasText("引用") && tt.HasText("回复")
	})
	if err := tt.Click("回复"); err != nil {
		t.Fatalf("click 回复: %v", err)
	}
	settleFrames(tt)

	if !tt.HasText("取消") || !tt.HasText("加入") {
		t.Fatalf("expected both 取消 and 加入 in inline comment card; texts=%v", tt.Texts())
	}
	tt.Type("不会提交的草稿")
	settleFrames(tt)
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	settleFrames(tt)

	if app.quote.replying.Peek() || app.quote.selection.Peek().gen != 0 {
		t.Fatalf("expected inline comment card to close after clicking 取消")
	}
	if got := len(app.compose.quotes.Peek()); got != 0 {
		t.Fatalf("expected 0 quotes after cancel, got %d", got)
	}
	assertNoReactiveViolations(t, tt)
}
