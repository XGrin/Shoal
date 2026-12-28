package ui

import (
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
)

func TestRewindRestore(t *testing.T) {
	for _, width := range []float32{1360, 390} {
		mc := client.NewMockGitPRClient(client.MockOptions{InstantStreaming: true})
		a := NewApp(mc, Options{Lang: LangZH})
		tt := newUITester(t, a.View, width, 860)
		defer tt.Close()
		selectSessionAndWait(t, tt, a, undoTestKey, width < 640)
		tt.Advance(time.Second)
		settleFrames(tt)
		if err := tt.Click("从这里重新编辑"); err != nil {
			t.Fatal(width, err)
		}
		waitForUI(t, tt, 3*time.Second, "file inventory", func() bool { return tt.HasExactText("保持原样") && tt.HasExactText("退回原样") })
		clickUndoControl(t, tt, "确认回退")
		waitForUI(t, tt, 3*time.Second, "rewind", func() bool { return tt.HasExactText("恢复对话") && a.draft.Peek() != "" })
		a.lang.Set(LangEN)
		waitForUI(t, tt, 3*time.Second, "localized restore", func() bool { return tt.HasExactText("Restore conversation") && !tt.HasExactText("恢复对话") })
		clickUndoControl(t, tt, "Restore conversation")
		waitForUI(t, tt, 3*time.Second, "restore", func() bool {
			return !tt.HasExactText("Restore conversation") && a.draft.Peek() == "" && len(a.rows.Peek()) > 0
		})
	}
}
