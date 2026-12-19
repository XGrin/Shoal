//go:build ios || android

package ui

import "github.com/XGrin/Shoal/internal/client"

const terminalAvailable = false

type panelTerminal struct{}

func newPanelTerminal(string) *panelTerminal           { return &panelTerminal{} }
func (*panelTerminal) start(*App, *panelTab)           {}
func (*panelTerminal) view(*workspacePanel, *panelTab) {}
func (*panelTerminal) close()                          {}
func (*App) syncOpenTerminalsFont(_ client.AppPrefs)   {}
