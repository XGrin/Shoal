//go:build windows

package platform

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ManagedProcess wraps an Agent subprocess inside a Windows Job Object configured with
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE so shutdown and parent crashes clean up the entire tree.
type ManagedProcess struct {
	cmd    *exec.Cmd
	job    windows.Handle
	done   chan struct{}
	waitMu sync.Mutex
	err    error
	jobMu  sync.Mutex
}

// StartManagedProcess starts cmd and assigns its process handle to a dedicated Job Object.
func StartManagedProcess(cmd *exec.Cmd) (*ManagedProcess, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("CreateJobObject: %w", err)
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("SetInformationJobObject: %w", err)
	}

	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = 3 * time.Second
	}
	if err := cmd.Start(); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}

	procHandle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("OpenProcess for job assignment: %w", err)
	}
	assignErr := windows.AssignProcessToJobObject(job, procHandle)
	_ = windows.CloseHandle(procHandle)
	if assignErr != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("AssignProcessToJobObject: %w", assignErr)
	}

	mp := &ManagedProcess{
		cmd:  cmd,
		job:  job,
		done: make(chan struct{}),
	}
	go func() {
		err := cmd.Wait()
		mp.waitMu.Lock()
		mp.err = err
		mp.waitMu.Unlock()
		mp.closeJob()
		close(mp.done)
	}()
	return mp, nil
}

func (p *ManagedProcess) closeJob() {
	p.jobMu.Lock()
	defer p.jobMu.Unlock()
	if p.job != 0 {
		_ = windows.CloseHandle(p.job)
		p.job = 0
	}
}

// PID returns the root child process ID.
func (p *ManagedProcess) PID() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// Wait blocks until the root subprocess exits.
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

// Shutdown waits briefly for graceful exit, then terminates the entire Windows Job Object.
func (p *ManagedProcess) Shutdown(grace time.Duration) error {
	if p == nil {
		return nil
	}
	if grace <= 0 {
		grace = 2 * time.Second
	}
	select {
	case <-p.done:
		return nil
	case <-time.After(grace):
	}

	p.jobMu.Lock()
	job := p.job
	p.jobMu.Unlock()
	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
	} else if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}

	select {
	case <-p.done:
		return nil
	case <-time.After(2 * time.Second):
		return fmt.Errorf("process %d did not exit after TerminateJobObject", p.PID())
	}
}

// Hangup reports that Windows has no tty hangup signal; a pseudoconsole is closed instead.
func Hangup(pid int) error {
	return errors.New("hangup is not supported on windows")
}

// KillGroup reports that Windows has no Unix process group SIGKILL; callers fall back to
// closing the pseudoconsole and killing the process.
func KillGroup(pid int) error {
	return errors.New("kill group is not supported on windows")
}

// ShellCommand builds a cmd.exe command that executes script verbatim.
// Passing script as an argv element lets Go's syscall.EscapeArg rewrite inner
// double quotes to \", which cmd.exe treats as a literal backslash rather than
// an escape; /S /C "<script>" via SysProcAttr.CmdLine strips only the outer
// quotes and leaves inner quotes intact.
func ShellCommand(script string) *exec.Cmd {
	cmd := exec.Command("cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: `cmd.exe /S /C "` + script + `"`,
	}
	return cmd
}

// PollableDup is a Unix-only helper for restoring netpoller-managed PTY I/O.
func PollableDup(*os.File) (*os.File, error) {
	return nil, errors.New("pollable dup is not supported on windows")
}
