//go:build ios || android

package ui

import "github.com/XGrin/Shoal/internal/client"

// The phone has no shell of its own: it bundles no Engine and no PTY, and every conversation
// it shows is on a remote Engine. MyGo's terminal plugin currently ships libghostty-vt only
// for desktop targets, and `mygo build -platform android/ios` fails if the mobile dependency
// graph imports plugins/terminal, so mobile builds omit the terminal view until upstream adds
// mobile libghostty-vt builds.
func terminalAvailable() bool { return false }

const localShell = false

type panelTerminal struct{}

func newPanelTerminal(string) *panelTerminal           { return &panelTerminal{} }
func (*panelTerminal) start(*App, *panelTab)           {}
func (*panelTerminal) view(*workspacePanel, *panelTab) {}
func (*panelTerminal) close()                          {}
func (*App) syncOpenTerminalsFont(_ client.AppPrefs)   {}

// The phone offers no terminal to run a command card's command in: canOpenTerminal is
// false on it, so no card shows the action.
func (*workspacePanel) runInTerminal(string) {}
