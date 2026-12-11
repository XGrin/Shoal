//go:build windows

package platform

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// InstanceLock enforces single-writer ownership over an Engine data directory on Windows.
// PID metadata lives in a sidecar file because reading a byte-range-locked file fails on Windows.
type InstanceLock struct {
	file    *os.File
	pidPath string
}

// AcquireInstanceLock acquires an exclusive non-blocking LockFileEx lock on <dataDir>/engine.lock.
func AcquireInstanceLock(dataDir string) (*InstanceLock, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	lockPath := filepath.Join(dataDir, "engine.lock")
	pidPath := filepath.Join(dataDir, "engine.lock.pid")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open instance lock: %w", err)
	}

	const maxRetries = 20
	var ol windows.Overlapped
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
	for attempt := 0; ; attempt++ {
		err = windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &ol)
		if err == nil {
			break
		}
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) && attempt < maxRetries {
			time.Sleep(15 * time.Millisecond)
			continue
		}
		_ = f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			holder := readTrimmed(pidPath)
			if holder == "" {
				holder = "unknown"
			}
			return nil, fmt.Errorf("another shoald engine is already running on %s (pid %s)", dataDir, holder)
		}
		return nil, fmt.Errorf("acquire LockFileEx: %w", err)
	}

	_ = os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())), 0o600)
	return &InstanceLock{file: f, pidPath: pidPath}, nil
}

// Release unlocks and closes the Windows instance lock.
func (l *InstanceLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	var ol windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ol)
	return f.Close()
}

// HolderPID probes whether another process holds the instance lock without disturbing it.
func HolderPID(dataDir string) (string, bool) {
	lockPath := filepath.Join(dataDir, "engine.lock")
	pidPath := filepath.Join(dataDir, "engine.lock.pid")
	f, err := os.OpenFile(lockPath, os.O_RDWR, 0o600)
	if err != nil {
		return "", false
	}
	defer f.Close()

	var ol windows.Overlapped
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
	if err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &ol); err == nil {
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ol)
		return "", false
	}
	pid := readTrimmed(pidPath)
	if pid == "" {
		pid = "unknown"
	}
	return pid, true
}

func readTrimmed(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
