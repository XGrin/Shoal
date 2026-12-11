//go:build unix

package platform

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// InstanceLock enforces single-writer ownership over an Engine data directory.
type InstanceLock struct {
	file *os.File
	path string
}

// AcquireInstanceLock acquires an exclusive non-blocking flock on <dataDir>/engine.lock.
func AcquireInstanceLock(dataDir string) (*InstanceLock, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	lockPath := filepath.Join(dataDir, "engine.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open instance lock: %w", err)
	}

	const maxRetries = 20
	for attempt := 0; ; attempt++ {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			break
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if (errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN)) && attempt < maxRetries {
			time.Sleep(15 * time.Millisecond)
			continue
		}
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			holder := readTrimmed(lockPath)
			if holder == "" {
				holder = "unknown"
			}
			return nil, fmt.Errorf("another shoald engine is already running on %s (pid %s)", dataDir, holder)
		}
		return nil, fmt.Errorf("acquire flock: %w", err)
	}

	_ = f.Truncate(0)
	_, _ = f.Seek(0, 0)
	_, _ = f.WriteString(strconv.Itoa(os.Getpid()))
	_ = f.Sync()

	return &InstanceLock{file: f, path: lockPath}, nil
}

// Release explicitly unlocks (so even duplicated FDs do not keep the lock) and closes the file.
func (l *InstanceLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	for {
		err := unix.Flock(int(f.Fd()), unix.LOCK_UN)
		if err == nil || !errors.Is(err, unix.EINTR) {
			break
		}
	}
	return f.Close()
}

// HolderPID probes whether another process holds the instance lock without disturbing it.
func HolderPID(dataDir string) (string, bool) {
	lockPath := filepath.Join(dataDir, "engine.lock")
	f, err := os.OpenFile(lockPath, os.O_RDWR, 0o600)
	if err != nil {
		return "", false
	}
	defer f.Close()

	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err == nil {
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
		return "", false
	}
	pid := readTrimmed(lockPath)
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
