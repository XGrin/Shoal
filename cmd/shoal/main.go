package main

import (
	"flag"
	"log"
	"strings"

	"github.com/XGrin/Shoal/internal/client"
	shoalui "github.com/XGrin/Shoal/internal/ui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	width := flag.Int("width", 1240, "initial window width in DIPs")
	height := flag.Int("height", 800, "initial window height in DIPs")
	themeFlag := flag.String("theme", "system", "initial theme: system, light, dark")
	langFlag := flag.String("lang", "zh", "initial language: zh, en")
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

	mock := client.NewMockClient(client.MockOptions{})
	app := shoalui.NewApp(mock, opts)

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
