package main

import (
	"context"
	"flag"
	"log"
	"runtime/debug"
	"strings"
	"sync"

	"github.com/XGrin/Shoal/internal/client"
	shoalui "github.com/XGrin/Shoal/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	// On desktop builds, re-execing self with --shoal-engine-daemon runs the headless Engine
	// and exits before initializing MyGo or any native GUI toolkit.
	maybeRunEngineDaemon()

	width := flag.Int("width", 1240, "initial window width in DIPs")
	height := flag.Int("height", 800, "initial window height in DIPs")
	themeFlag := flag.String("theme", "system", "initial theme: system, light, dark")
	langFlag := flag.String("lang", "zh", "initial language: zh, en")
	bf := registerBackendFlags()
	flag.Parse()

	// Skip persisted window geometry when explicit dimensions are requested via CLI flags.
	stateKey := "main"
	themeFlagSet := false
	langFlagSet := false
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "width", "height":
			stateKey = ""
		case "theme":
			themeFlagSet = true
		case "lang":
			langFlagSet = true
		}
	})

	opts := shoalui.Options{
		AppVersion:    resolveAppVersion(mygo.App.Version(), mainModuleVersion()),
		Theme:         parseTheme(*themeFlag),
		Lang:          parseLang(*langFlag),
		OnThemeChange: applyNativeTheme,
		IsAppActive:   mygo.App.IsActive,
		// The UI syncs the badge while NewApp still runs, before App.Run; MyGo only
		// accepts it once the application is ready.
		SetBadgeCount: func(n int) { mygo.App.WhenReady(func() { mygo.App.SetBadgeCount(n) }) },
		SendNotification: func(title, subtitle, body string, silent bool) {
			_ = mygo.NewNotification(mygo.NotificationOptions{
				Title:    title,
				Subtitle: subtitle,
				Body:     body,
				Silent:   silent,
			}).Show()
		},
	}

	cleanupAttachments := initAttachmentActions(&opts)
	opts.RevealPath = mygo.Shell.ShowItemInFolder
	opts.OpenPath = mygo.Shell.OpenPath
	c, cleanup := initClient(bf, &opts)
	if opts.GetAppPrefs != nil {
		savedPrefs := opts.GetAppPrefs()
		if !themeFlagSet {
			opts.Theme = parseTheme(savedPrefs.Theme)
		}
		if !langFlagSet {
			opts.Lang = parseLang(savedPrefs.Language)
		}
	}
	applyNativeTheme(opts.Theme)

	var app *shoalui.App
	var winMu sync.Mutex
	var mainWin *mygo.Window
	var pendingAlwaysOnTop bool
	attachMainWindow := wireDesktopWindowHooks(&opts, &winMu, &mainWin, &pendingAlwaysOnTop, func() *shoalui.App { return app })

	var once sync.Once
	runCleanup := func() {
		once.Do(func() {
			if app != nil {
				app.Flush()
			}
			if cleanup != nil {
				cleanup()
			}
			opts.PictureStore.Flush()
			cleanupAttachments()
		})
	}
	mygo.App.OnQuit(runCleanup)
	defer runCleanup()
	if mgr, ok := c.(client.RemoteHostManager); ok {
		// Reconnect & catch up events whenever returning from iOS background or system sleep.
		mygo.App.OnActivate(func(_ bool) {
			mgr.ResumeAllHosts(context.Background())
		})
		mygo.Power.OnResume(func() {
			mgr.ResumeAllHosts(context.Background())
		})
	}
	app = shoalui.NewApp(c, opts)

	mygo.App.WhenReady(func() {
		w := mygo.NewWindow(mygo.WindowOptions{
			Title:                "Shoal",
			Width:                *width,
			Height:               *height,
			MinWidth:             360,
			MinHeight:            540,
			StateKey:             stateKey,
			TitleBarStyle:        mygo.TitleBarHiddenInset,
			TrafficLightPosition: &mygo.Point{X: 16, Y: 13},
			TitleBarHeight:       40,
			BackgroundColor:      shoalui.WindowBackground,
			Content:              ui.View(app.View),
		})
		winMu.Lock()
		mainWin = w
		onTop := pendingAlwaysOnTop
		winMu.Unlock()
		attachMainWindow(w)
		if onTop {
			w.SetAlwaysOnTop(true)
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func applyNativeTheme(mode shoalui.ThemeMode) {
	switch mode {
	case shoalui.ThemeLight:
		mygo.Theme.SetSource(mygo.ThemeLight)
	case shoalui.ThemeDark:
		mygo.Theme.SetSource(mygo.ThemeDark)
	default:
		mygo.Theme.SetSource(mygo.ThemeSystem)
	}
}

func mainModuleVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		return bi.Main.Version
	}
	return ""
}

func resolveAppVersion(bundleVersion, moduleVersion string) string {
	if v := strings.TrimSpace(bundleVersion); v != "" {
		return v
	}
	if v := strings.TrimSpace(moduleVersion); v != "" && v != "(devel)" {
		return v
	}
	return ""
}

func parseTheme(v string) shoalui.ThemeMode {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "light":
		return shoalui.ThemeLight
	case "dark":
		return shoalui.ThemeDark
	default:
		return shoalui.ThemeSystem
	}
}

func parseLang(v string) shoalui.Lang {
	if strings.EqualFold(strings.TrimSpace(v), "en") {
		return shoalui.LangEN
	}
	return shoalui.LangZH
}
