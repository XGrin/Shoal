//go:build unix

package platform

import (
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// ManagedProcess wraps an Agent subprocess in its own process group so termination
// reliably cleans up descendant processes without killing unrelated host processes.
type ManagedProcess struct {
	cmd    *exec.Cmd
	pgid   int
	done   chan struct{}
	waitMu sync.Mutex
	err    error
}

// StartManagedProcess starts cmd in its own Unix process group.
func StartManagedProcess(cmd *exec.Cmd) (*ManagedProcess, error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = 3 * time.Second
	}

	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pgid := cmd.Process.Pid
	mp := &ManagedProcess{
		cmd:  cmd,
		pgid: pgid,
		done: make(chan struct{}),
	}
	go func() {
		err := cmd.Wait()
		mp.waitMu.Lock()
		mp.err = err
		mp.waitMu.Unlock()
		close(mp.done)
	}()
	return mp, nil
}

// PID returns the root child process ID.
func (p *ManagedProcess) PID() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// Wait blocks until the root subprocess exits and returns its exit error.
func (p *ManagedProcess) Wait() error {
	if p == nil {
		return nil
	}
	<-p.done
	p.waitMu.Lock()
	defer p.waitMu.Unlock()
	return p.err
}

// Done returns a channel closed when the root subprocess exits.
func (p *ManagedProcess) Done() <-chan struct{} {
	if p == nil {
		return nil
	}
	return p.done
}

// Shutdown sends SIGTERM to the entire process group, waits up to grace, and escalates to SIGKILL.
func (p *ManagedProcess) Shutdown(grace time.Duration) error {
	if p == nil || p.pgid <= 0 {
		return nil
	}
	if grace <= 0 {
		grace = 2 * time.Second
	}

	rootExited := false
	select {
	case <-p.done:
		rootExited = true
		if err := syscall.Kill(-p.pgid, 0); errors.Is(err, syscall.ESRCH) {
			return nil
		}
	default:
	}

	// Send SIGTERM to the process group (-pgid) while members remain.
	_ = syscall.Kill(-p.pgid, syscall.SIGTERM)

	deadline := time.NewTimer(grace)
	defer deadline.Stop()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()

	doneCh := p.done
	if rootExited {
		doneCh = nil
	}

	for {
		select {
		case <-doneCh:
			rootExited = true
			doneCh = nil // disable case so select never busy-spins while descendants exit
			if err := syscall.Kill(-p.pgid, 0); errors.Is(err, syscall.ESRCH) {
				return nil
			}
		case <-deadline.C:
			_ = syscall.Kill(-p.pgid, syscall.SIGKILL)
			if !rootExited {
				select {
				case <-p.done:
				case <-time.After(1 * time.Second):
					return fmt.Errorf("process group %d did not exit after SIGKILL", p.pgid)
				}
			}
			return nil
		case <-ticker.C:
			if err := syscall.Kill(-p.pgid, 0); errors.Is(err, syscall.ESRCH) {
				if !rootExited {
					<-p.done
				}
				return nil
			}
		}
	}
}

// Hangup sends SIGHUP to the process group pid leads, the signal a tty sends its session
// when the terminal closes. The group is a session leader's, so the signal reaches the
// shell and, in a shell without job control, everything it runs.
func Hangup(pid int) error {
	return syscall.Kill(-pid, syscall.SIGHUP)
}
