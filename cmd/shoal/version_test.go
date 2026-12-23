package main

import (
	"testing"

	"github.com/egoist/mygo"
)

func TestResolveAppVersion(t *testing.T) {
	cases := []struct {
		name          string
		bundleVersion string
		moduleVersion string
		want          string
	}{
		{name: "dev build empty and devel", bundleVersion: "", moduleVersion: "(devel)", want: ""},
		{name: "dev build both empty", bundleVersion: "", moduleVersion: "", want: ""},
		{name: "packaged release bundle wins", bundleVersion: "0.1.0", moduleVersion: "(devel)", want: "0.1.0"},
		{name: "tagged go install module", bundleVersion: "", moduleVersion: "v0.2.3", want: "v0.2.3"},
		{name: "bundle overrides module", bundleVersion: "0.3.0", moduleVersion: "v0.2.3", want: "0.3.0"},
	}
	for _, tc := range cases {
		if got := resolveAppVersion(tc.bundleVersion, tc.moduleVersion); got != tc.want {
			t.Errorf("%s: resolveAppVersion(%q, %q) = %q, want %q", tc.name, tc.bundleVersion, tc.moduleVersion, got, tc.want)
		}
	}

	// Unpackaged local test/dev binary has no bundle version and module version "(devel)".
	if got := resolveAppVersion(mygo.App.Version(), mainModuleVersion()); got != "" {
		t.Fatalf("unpackaged dev binary resolved version %q, want empty", got)
	}
}
