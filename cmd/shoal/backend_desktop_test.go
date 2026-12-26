//go:build !ios && !android

package main

import (
	"strings"
	"testing"

	shoalui "github.com/XGrin/Shoal/internal/ui"
	"github.com/egoist/mygo"
)

type stubQuitGuardApp struct {
	confirmQuit bool
	unsaved     int
	running     int
	lang        shoalui.Lang
}

func (s stubQuitGuardApp) ShouldConfirmQuit() bool   { return s.confirmQuit }
func (s stubQuitGuardApp) UnsavedFileCount() int     { return s.unsaved }
func (s stubQuitGuardApp) ActiveRunningCount() int   { return s.running }
func (s stubQuitGuardApp) CurrentLang() shoalui.Lang { return s.lang }

func TestDesktopQuitGuardWindowCloseAndBeforeQuitCoordination(t *testing.T) {
	t.Run("window close cancel prevents close without locking out future prompts", func(t *testing.T) {
		prompts := 0
		var gotParent *mygo.Window
		win := &mygo.Window{}
		guard := &desktopQuitGuard{
			prompt: func(parent *mygo.Window, _, _, _ string, _ []string) bool {
				prompts++
				gotParent = parent
				return false
			},
		}
		app := stubQuitGuardApp{unsaved: 1, lang: shoalui.LangZH}
		if !guard.handleWindowClose(app, win) {
			t.Fatal("expected cancel on window close to prevent close")
		}
		if gotParent != win {
			t.Fatalf("expected dialog parent to be closing window %p, got %p", win, gotParent)
		}
		// Clicking close again should prompt again.
		if !guard.handleWindowClose(app, win) {
			t.Fatal("expected second cancel to also prevent close")
		}
		if prompts != 2 {
			t.Fatalf("expected 2 prompts, got %d", prompts)
		}
	})

	t.Run("window close confirm suppresses duplicate OnBeforeQuit prompt", func(t *testing.T) {
		prompts := 0
		win := &mygo.Window{}
		guard := &desktopQuitGuard{
			prompt: func(_ *mygo.Window, _, _, _ string, _ []string) bool {
				prompts++
				return true
			},
		}
		app := stubQuitGuardApp{unsaved: 2, lang: shoalui.LangEN}
		if guard.handleWindowClose(app, win) {
			t.Fatal("expected confirm on window close to allow close")
		}
		if guard.handleBeforeQuit(app, nil, false) {
			t.Fatal("expected follow-up OnBeforeQuit after confirmed window close not to prevent")
		}
		if prompts != 1 {
			t.Fatalf("expected single prompt across OnClose + OnBeforeQuit, got %d", prompts)
		}
	})

	t.Run("Cmd+Q confirm suppresses duplicate OnClose prompt and reset re-arms", func(t *testing.T) {
		prompts := 0
		win := &mygo.Window{}
		guard := &desktopQuitGuard{
			prompt: func(_ *mygo.Window, _, _, _ string, _ []string) bool {
				prompts++
				return true
			},
		}
		app := stubQuitGuardApp{confirmQuit: true, running: 1, lang: shoalui.LangZH}
		if guard.handleBeforeQuit(app, win, false) {
			t.Fatal("expected confirm on OnBeforeQuit to allow quit")
		}
		if guard.handleWindowClose(app, win) {
			t.Fatal("expected follow-up OnClose after confirmed OnBeforeQuit not to prevent")
		}
		if prompts != 1 {
			t.Fatalf("expected single prompt across OnBeforeQuit + OnClose, got %d", prompts)
		}
		guard.reset()
		if guard.handleBeforeQuit(app, win, false) {
			t.Fatal("expected confirmed prompt after reset to allow quit")
		}
		if prompts != 2 {
			t.Fatalf("expected prompt after reset, got %d", prompts)
		}
	})

	t.Run("SessionEnding skips both OnBeforeQuit and subsequent OnClose", func(t *testing.T) {
		prompts := 0
		win := &mygo.Window{}
		guard := &desktopQuitGuard{
			prompt: func(_ *mygo.Window, _, _, _ string, _ []string) bool {
				prompts++
				return false
			},
		}
		app := stubQuitGuardApp{confirmQuit: true, unsaved: 3, lang: shoalui.LangEN}
		if guard.handleBeforeQuit(app, win, true) {
			t.Fatal("SessionEnding must not prevent quit")
		}
		if guard.handleWindowClose(app, win) {
			t.Fatal("OnClose after SessionEnding must not prevent or prompt")
		}
		if prompts != 0 {
			t.Fatalf("expected 0 prompts during SessionEnding, got %d", prompts)
		}
	})

	t.Run("no prompt when confirmQuit is off and no unsaved files", func(t *testing.T) {
		prompts := 0
		guard := &desktopQuitGuard{
			prompt: func(_ *mygo.Window, _, _, _ string, _ []string) bool {
				prompts++
				return false
			},
		}
		app := stubQuitGuardApp{confirmQuit: false, unsaved: 0, running: 2, lang: shoalui.LangZH}
		if guard.handleWindowClose(app, &mygo.Window{}) {
			t.Fatal("expected clean window close not to prevent")
		}
		if guard.handleBeforeQuit(app, &mygo.Window{}, false) {
			t.Fatal("expected clean OnBeforeQuit not to prevent")
		}
		if prompts != 0 {
			t.Fatalf("expected 0 prompts when clean and confirmQuit=false, got %d", prompts)
		}
	})
}

func TestQuitConfirmPrompt(t *testing.T) {
	tests := []struct {
		name       string
		lang       shoalui.Lang
		running    int
		unsaved    int
		wantTitle  string
		wantDetail []string
		noDetail   bool
	}{
		{
			name:      "zh idle clean",
			lang:      shoalui.LangZH,
			wantTitle: "退出 Shoal？",
			noDetail:  true,
		},
		{
			name:       "zh running only",
			lang:       shoalui.LangZH,
			running:    2,
			wantTitle:  "退出 Shoal？",
			wantDetail: []string{"当前有 2 个活跃会话仍在运行。"},
		},
		{
			name:       "zh unsaved only",
			lang:       shoalui.LangZH,
			unsaved:    1,
			wantTitle:  "退出 Shoal？",
			wantDetail: []string{"当前有 1 个未保存的文件编辑，退出后将会丢失。"},
		},
		{
			name:       "zh running and unsaved",
			lang:       shoalui.LangZH,
			running:    2,
			unsaved:    3,
			wantTitle:  "退出 Shoal？",
			wantDetail: []string{"当前有 2 个活跃会话仍在运行。", "当前有 3 个未保存的文件编辑，退出后将会丢失。"},
		},
		{
			name:       "en unsaved singular",
			lang:       shoalui.LangEN,
			unsaved:    1,
			wantTitle:  "Quit Shoal?",
			wantDetail: []string{"1 unsaved file has changes that will be lost."},
		},
		{
			name:       "en running and unsaved plural",
			lang:       shoalui.LangEN,
			running:    1,
			unsaved:    2,
			wantTitle:  "Quit Shoal?",
			wantDetail: []string{"1 active session(s) are still running.", "2 unsaved files have changes that will be lost."},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			title, msg, detail, buttons := quitConfirmPrompt(tc.lang, tc.running, tc.unsaved)
			if title != tc.wantTitle {
				t.Fatalf("title = %q, want %q", title, tc.wantTitle)
			}
			if msg == "" || len(buttons) != 2 {
				t.Fatalf("unexpected msg=%q buttons=%v", msg, buttons)
			}
			if tc.noDetail {
				if detail != "" {
					t.Fatalf("expected empty detail, got %q", detail)
				}
				return
			}
			for _, sub := range tc.wantDetail {
				if !strings.Contains(detail, sub) {
					t.Fatalf("detail %q missing %q", detail, sub)
				}
			}
		})
	}
}
