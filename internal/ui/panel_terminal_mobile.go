//go:build ios || android

package ui

import (
	"sync"

	"github.com/egoist/mygo/plugins/terminal"
)

// The phone has no shell of its own: it bundles no Engine and no PTY, and every conversation
// it shows is on a remote Engine, which hosts the terminal. The terminal view shows it where
// MyGo has a build of its terminal library for the platform. Load is asked when a view is
// about to need the answer, not as the package starts: a library that is not found at
// startup, before the app's resources are where Load looks for them, would otherwise be
// recorded as missing for good.
var (
	terminalAvailable = sync.OnceValue(func() bool { return terminal.Load() == nil })
	localShell        = false
)
