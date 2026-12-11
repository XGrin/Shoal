package main

import (
	"context"
	"flag"
	"log"
	"strings"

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
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "width" || f.Name == "height" {
			stateKey = ""
		}
	})

	opts := shoalui.Options{
		Theme: parseTheme(*themeFlag),
		Lang:  parseLang(*langFlag),
	}

	c, cleanup := initClient(bf, &opts)
	if cleanup != nil {
		mygo.App.OnQuit(cleanup)
	}
	if mgr, ok := c.(client.RemoteHostManager); ok {
		// Reconnect & catch up events whenever returning from iOS background or system sleep.
		mygo.App.OnActivate(func(_ bool) {
			mgr.ResumeAllHosts(context.Background())
		})
		mygo.Power.OnResume(func() {
			mgr.ResumeAllHosts(context.Background())
		})
	}
	app := shoalui.NewApp(c, opts)

	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:     "Shoal",
			Width:     *width,
			Height:    *height,
			MinWidth:  360,
			MinHeight: 540,
			StateKey:  stateKey,
			Content:   ui.View(app.View),
		})
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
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
