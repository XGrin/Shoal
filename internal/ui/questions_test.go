package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/protocol"
	myui "github.com/egoist/mygo/ui"
)

func TestQuestionDockReviewAndSubmit(t *testing.T) {
	m := client.NewMockClient(client.MockOptions{InstantStreaming: true})
	a := NewApp(m, Options{Theme: ThemeLight, Lang: LangZH})
	tt := newUITester(t, a.View, 1200, 900)
	defer tt.Close()
	tt.Frame()
	click := func(label string) {
		t.Helper()
		tt.Advance(time.Second)
		settleFrames(tt)
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v %q", label, err, tt.Texts())
		}
		settleFrames(tt)
	}
	click("确认允许一次")
	waitForUI(t, tt, 3*time.Second, "idle", func() bool { return a.activeSess.Peek().State == client.SessionIdle })
	if err := m.SendMessage(context.Background(), a.activeKey.Peek(), "演示问答", client.SendOptions{}); err != nil {
		t.Fatal(err)
	}
	waitForUI(t, tt, 3*time.Second, "question", func() bool { return tt.HasText("React") && tt.HasText("有 3 个问题待回答") })
	click("Vue")
	click("Web")
	click("Android")
	click("下一题")
	click("输入回答")
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if !tt.HasText("项目叫什么名字？") {
		t.Fatal("empty input advanced")
	}
	click("跳过")
	if !tt.HasText("核对回答") {
		t.Fatal(tt.Texts())
	}
	click("技术栈")
	click("其他，请填写")
	tt.Type("Solid")
	settleFrames(tt)
	if picks := a.pendingApprovalPeek().form.picks[0].Peek(); len(picks) != 0 {
		t.Fatalf("stale selection %v", picks)
	}
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)
	if !tt.HasText("Solid") || tt.HasText("Vue") {
		t.Fatal(tt.Texts())
	}
	click("提交回答")
	waitForUI(t, tt, 3*time.Second, "resolved", func() bool { return tt.HasText("已回答 2/3") })
	click("已回答 2/3")
	if !tt.HasText("Solid") || !tt.HasText("Web、Android") {
		t.Fatal(tt.Texts())
	}
}

func TestNarrowQuestionReview(t *testing.T) {
	q := &protocol.UserQuestion{Questions: []protocol.Question{{ID: "a", Header: "技术栈", Text: "框架"}}, QuestionResponse: protocol.QuestionResponse{Answers: map[string]protocol.Answer{"a": {Custom: strings.Repeat("长回答", 60)}}}}
	tt := newUITester(t, func() { myui.Column().Children(func() { questionRows(q, LangZH.approvalText, func(int) {}) }) }, 390, 844)
	defer tt.Close()
	settleFrames(tt)
	row, ok := tt.Find("技术栈")
	value, found := tt.Find(q.Answers["a"].Custom)
	if !ok || !found || value.X-row.X < 32 || value.X+value.W > row.X+row.W {
		t.Fatalf("answer displaced label: row=%v value=%v", row, value)
	}
}
