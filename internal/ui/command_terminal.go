package ui

// commandPanel is the panel whose terminal runs a command card's command: the one showing
// the conversation, for a side chat; the active conversation's, for the transcript. nil
// when the transcript shows no conversation.
func (a *App) commandPanel() *workspacePanel {
	shell := a.shellApp()
	if a.lane != nil && a.lane.panel != nil {
		return a.lane.panel
	}
	tgt := shell.currentPanelTarget()
	if tgt.parent == "" {
		return nil
	}
	return &workspacePanel{App: shell, panelTarget: tgt, state: shell.panelSessionFor(tgt.scopeKey())}
}

// terminalTab is the panel's terminal a command goes to: the one showing, else the last
// opened; nil when the panel has none.
func (st *panelSessionState) terminalTab() *panelTab {
	var last *panelTab
	for _, tab := range st.tabs.Peek() {
		if tab.kind != tabTerminal {
			continue
		}
		if tab.id == st.activeTabID.Peek() {
			return tab
		}
		last = tab
	}
	return last
}
