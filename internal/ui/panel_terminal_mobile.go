//go:build ios || android

package ui

const terminalAvailable = false

type panelTerminal struct{}

func newPanelTerminal(string) *panelTerminal           { return &panelTerminal{} }
func (*panelTerminal) start(*App, *panelTab)           {}
func (*panelTerminal) view(*workspacePanel, *panelTab) {}
func (*panelTerminal) close()                          {}
