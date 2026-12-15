package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/client"
	"github.com/XGrin/Shoal/internal/engine"
	"github.com/XGrin/Shoal/internal/transport"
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
	tt := newUITester(t, a.View, 1100, 740)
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
	tt := newUITester(t, a.View, 1000, 760)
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

func TestRemoteProjectPickerTouch(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	repo := filepath.Join(home, "Projects", "example")
	for _, path := range []string{filepath.Join(repo, ".jj"), filepath.Join(home, ".hidden")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "private.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	eng, err := engine.Open(engine.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	token, err := transport.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	tokens := transport.NewTokenStore()
	tokens.AddToken("pad", token)
	srv := transport.NewServer(eng, tokens, transport.ServerOptions{LoopbackOnly: true})
	url, err := srv.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	c := client.NewEngineClient(client.EngineClientOptions{})
	defer c.Close()
	c.AddHost(client.HostConfig{ID: "mac", Kind: client.HostRemote, Name: "Mac", URL: url, Token: token})
	if err = c.ConnectHost(context.Background(), "mac"); err != nil {
		t.Fatal(err)
	}
	a := NewApp(c, Options{Lang: LangZH})
	tt := newUITester(t, a.View, 1194, 834)
	defer tt.Close()
	settleFrames(tt)
	a.openProjectPicker("mac", true, false)
	tap := func(label string) {
		t.Helper()
		waitForUI(t, tt, 2*time.Second, label, func() bool { return tt.HasText(label) })
		tt.Advance(250 * time.Millisecond)
		settleFrames(tt)
		r, ok := tt.Find(label)
		if !ok {
			t.Fatal(label)
		}
		tt.FingerDown(r.Center())
		tt.FingerUp(r.Center())
		settleFrames(tt)
	}
	waitForUI(t, tt, 2*time.Second, "home", func() bool { return tt.HasText("Projects") })
	if tt.HasText(".hidden") || tt.HasText("private.txt") {
		t.Fatal("unexpected file or hidden folder")
	}
	if tt.HasText("上一级") || !tt.HasText(filepath.Dir(home)) {
		t.Fatal("expected parent in header only")
	}
	tt.Resize(390, 844)
	settleFrames(tt)
	tap("Projects")
	waitForUI(t, tt, 2*time.Second, "child", func() bool { return tt.HasText("example") })
	if tt.HasText("上一级") {
		t.Fatal("duplicate parent row")
	}
	tap("Mac")
	tap("Projects")
	tap("搜索文件夹…")
	tt.Type("amp")
	settleFrames(tt)
	tap("example")
	tap("添加此文件夹")
	waitForUI(t, tt, 3*time.Second, "remote project added", func() bool { return a.currentWorkspace().RootPath == repo })
	if a.currentWorkspace().HostID != "mac" {
		t.Fatal("wrong host")
	}
}
