package projectdir

import "testing"

func TestNetworkPath(t *testing.T) {
	for _, p := range []string{`\\server\share`, `\\?\C:\`, `\\.\device`, `//server/share`, `/\server`, `\/server`} {
		if !networkPath(p) {
			t.Error(p)
		}
	}
	for _, p := range []string{`C:\project`, "/home/user", ""} {
		if networkPath(p) {
			t.Error(p)
		}
	}
}
