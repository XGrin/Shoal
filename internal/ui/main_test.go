package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func selectSessionAndWait(t *testing.T, tt *myui.Tester, app *App, key client.SessionKey, pushMobile bool) {
	t.Helper()
	targetPath := fmt.Sprintf("/session/%s/%s", key.HostID, key.SessionID)
	app.selectSession(key, pushMobile)
	wantGen := app.selectGen
	waitForUI(t, tt, 2*time.Second, fmt.Sprintf("select session %s", key.SessionID), func() bool {
		if app.selectDoneGen < wantGen || app.activeKey.Peek() != key {
			return false
		}
		if pushMobile && app.router.Path() != targetPath {
			return false
		}
		return true
	})
	settleFrames(tt)
}

func newUITester(t testing.TB, view func(), width, height float32) *myui.Tester {
	t.Helper()
	_, file, line, _ := runtime.Caller(1)
	tt := myui.NewTester(view, width, height)
	t.Cleanup(func() {
		if writes := ownedWriteLocations(tt); len(writes) > 0 {
			t.Errorf("UI tester created at %s:%d wrote signals during view computation:\n%s", filepath.Base(file), line, strings.Join(writes, "\n"))
		}
	})
	return tt
}

func ownedWriteLocations(tt *myui.Tester) []string {
	writes := slices.Clone(tt.OwnedWrites())
	slices.Sort(writes)
	return slices.Compact(writes)
}

func TestMain(m *testing.M) {
	// Tester diagnostics accumulate across windows. Keep a baseline before any UI
	// tests run so every interaction is checked, including windows closed mid-test.
	diagnostics := myui.NewTester(func() {}, 1, 1)
	diagnostics.Close()
	code := m.Run()
	writes := ownedWriteLocations(diagnostics)
	if len(writes) > 0 {
		fmt.Fprintln(os.Stderr, "UI tests wrote signals during view computation:")
		for _, at := range writes {
			fmt.Fprintln(os.Stderr, at)
		}
		code = 1
	}
	os.Exit(code)
}
