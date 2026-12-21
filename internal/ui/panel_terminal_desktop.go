//go:build !ios && !android

package ui

// terminalAvailable is that this platform runs MyGo's terminal view; the library it binds
// is built for every desktop platform, and New loads it when a terminal starts.
func terminalAvailable() bool { return true }

// localShell is that this machine runs the shell of a conversation on it, from a PTY of
// its own; a conversation on another host has its Engine run the shell.
const localShell = true
