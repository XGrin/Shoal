package harness

import (
	"testing"
	"time"
)

func TestStderrTailDrainWaitsForDoneAndRespectsTimeout(t *testing.T) {
	tail := NewStderrTail(DefaultStderrCap)
	done := make(chan struct{})
	go func() {
		time.Sleep(20 * time.Millisecond)
		_, _ = tail.Write([]byte("fatal stderr line\n"))
		close(done)
	}()

	got := tail.Drain(done, time.Second)
	if got != "fatal stderr line" {
		t.Fatalf("expected drained stderr line, got %q", got)
	}

	never := make(chan struct{})
	start := time.Now()
	if got := tail.Drain(never, 30*time.Millisecond); got != "fatal stderr line" {
		t.Fatalf("expected buffered stderr on timeout, got %q", got)
	}
	if time.Since(start) < 20*time.Millisecond {
		t.Fatalf("expected Drain to wait until timeout when done stays open")
	}
}
