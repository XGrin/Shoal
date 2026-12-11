//go:build windows

package localengine

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func spawnDetached(bin string, args, extraEnv []string, logPath string) (int, error) {
	baseFlags := uint32(windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW)
	// Try breaking away from any parent Job Object (e.g. installer/IDE launchers) so closing UI
	// cannot tear down shoald; fall back to baseFlags if parent Job forbids breakaway.
	pid, err := trySpawnDetached(bin, args, extraEnv, logPath, baseFlags|windows.CREATE_BREAKAWAY_FROM_JOB)
	if err == nil {
		return pid, nil
	}
	return trySpawnDetached(bin, args, extraEnv, logPath, baseFlags)
}

func trySpawnDetached(bin string, args, extraEnv []string, logPath string, flags uint32) (int, error) {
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
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: flags,
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	if err := cmd.Process.Release(); err != nil {
		return pid, err
	}
	return pid, nil
}
