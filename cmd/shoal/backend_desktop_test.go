//go:build !ios && !android

package main

import (
	"strings"
	"testing"

	shoalui "github.com/XGrin/Shoal/internal/ui"
)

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
