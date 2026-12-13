//go:build !ios && !android

package ui

import "testing"

func TestTerminalThemeAndFontDefaults(t *testing.T) {
	if fam := terminalFontFamily(); fam != "monospace" {
		t.Fatalf("terminalFontFamily() = %q, want monospace", fam)
	}
	lt, dt := shoalTerminalLightTheme(), shoalTerminalDarkTheme()
	if lt.Background == dt.Background {
		t.Fatal("expected distinct light and dark terminal backgrounds")
	}
}
