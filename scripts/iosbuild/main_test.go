package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestProfiles(t *testing.T) {
	const folder = "../../patches/mygo/v1.0.0-beta.13"
	for _, tc := range []struct {
		legacy bool
		want   []string
	}{
		{false, []string{"002-ios-keyboard.patch"}},
		{true, []string{"001-ios16.patch", "002-ios-keyboard.patch"}},
	} {
		got, err := series(folder, tc.legacy)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Fatalf("legacy=%v: %v, %v", tc.legacy, got, err)
		}
	}
}

func TestInvalidSeries(t *testing.T) {
	for _, tc := range []struct{ name, common string }{
		{"missing", "keyboard.patch\nmissing.patch"},
		{"duplicate", "keyboard.patch\ncompat.patch"},
		{"unlisted", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{"common.series": tc.common, "ios16.series": "compat.patch", "keyboard.patch": "", "compat.patch": ""}
			if tc.name == "unlisted" {
				files["common.series"] = "keyboard.patch"
				files["extra.patch"] = ""
			}
			for name, data := range files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := series(dir, false); err == nil {
				t.Fatal("accepted invalid patch list")
			}
		})
	}
}
