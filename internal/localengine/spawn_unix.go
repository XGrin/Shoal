//go:build unix && !ios && !android

package localengine

import (
	"os"
	"os/exec"
	"syscall"
)

func spawnDetached(bin string, args, extraEnv []string, logPath string) (int, error) {
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer logFile.Close()

	devNull, err := os.Open(os.DevNull)
	if err != nil {
		return 0, err
	}
	defer devNull.Close()

	cmd := exec.Command(bin, args...)
	cmd.Stdin = devNull
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	// Start in a new session so closing the desktop GUI process never sends SIGHUP/SIGTERM to shoald.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	// Release handle immediately so shoald outlives the desktop UI independently.
	if err := cmd.Process.Release(); err != nil {
		return pid, err
	}
	return pid, nil
}
