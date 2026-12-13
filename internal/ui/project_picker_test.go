package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

func TestProjectPickerFolderNavigation(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, ".hidden")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 95; i++ {
		if err := os.Mkdir(filepath.Join(dir, fmt.Sprintf("repo%02d", i)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := myui.NewTester(a.View, 1100, 740)
	defer tt.Close()
	settleFrames(tt)
	a.openProjectPicker("local-mac", true, false)
	settleFrames(tt)
	prefix := parent + string(filepath.Separator)
	tt.Type(prefix)
	settleFrames(tt)
	if a.paletteQuery.Peek() != prefix {
		t.Fatal("typing a separator entered a directory")
	}
	tt.Type(".hidden")
	settleFrames(tt)
	tt.Key(0, myui.KeyEnter)
	waitForUI(t, tt, 3*time.Second, "folders", func() bool { return tt.HasText("repo00") })
	tt.Type("repo94")
	settleFrames(tt)
	if !tt.HasText("repo94") {
		t.Fatal("missing directory beyond first 80")
	}
	tt.Key(0, myui.KeyTab)
	waitForUI(t, tt, 3*time.Second, "open matching folder", func() bool { return tt.HasText("添加此文件夹") && tt.HasText("repo94") })
	tt.Key(0, myui.KeyBackspace)
	waitForUI(t, tt, 3*time.Second, "back to parent", func() bool { return tt.HasText("repo00") })
	tt.Type("repo94")
	settleFrames(tt)
	tt.Key(myui.Cmd, myui.KeyEnter)
	settleFrames(tt)
	if a.paletteOpen.Peek() || a.currentWorkspace().RootPath != filepath.Join(dir, "repo94") || a.activeKey.Peek().SessionID != "" {
		t.Fatalf("direct add failed: %v", tt.Texts())
	}
}

func TestProjectPickerHeightRetargets(t *testing.T) {
	a := NewApp(client.NewMockClient(client.MockOptions{}), Options{Lang: LangZH})
	tt := myui.NewTester(a.View, 1000, 760)
	defer tt.Close()
	settleFrames(tt)
	a.openProjectPicker("local-mac", true, false)
	settleFrames(tt)
	tt.Advance(240 * time.Millisecond)
	footer := func() float32 {
		t.Helper()
		r, ok := tt.Find("esc")
		if !ok {
			t.Fatal("missing footer")
		}
		return r.Y
	}
	initial := footer()
	tt.Type("no-such-location")
	tt.Frame()
	midway := footer()
	tt.Advance(180 * time.Millisecond)
	expanded := footer()
	if !(initial < midway && midway < expanded) {
		t.Fatalf("expected animated height, got %v, %v, %v", initial, midway, expanded)
	}
	tt.Key(0, myui.KeyEscape)
	tt.Frame()
	tt.Type("no-such-location")
	tt.Advance(200 * time.Millisecond)
	if footer() != expanded {
		t.Fatal("interrupted animation lost its target")
	}
	tt.SetReduceMotion(true)
	tt.Key(0, myui.KeyEscape)
	tt.Frame()
	if footer() != initial {
		t.Fatal("reduced motion should settle immediately")
	}
}

func TestRemoteLocationPaths(t *testing.T) {
	windows := pathsFor(client.Host{Kind: client.HostRemote, OS: "Windows"})
	if !windows.same(`C:\Repo\topic`, "c:/repo/topic/") || windows.base(`C:\Repo\topic`) != "topic" {
		t.Fatal("Windows checkout path")
	}
	linux := pathsFor(client.Host{Kind: client.HostRemote, OS: "linux"})
	if linux.same("/Repo", "/repo") || !linux.same("/repo/./", "/repo") {
		t.Fatal("Linux checkout path")
	}
}
