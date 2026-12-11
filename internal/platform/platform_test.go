package platform

import (
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestInstanceLockMutualExclusionAndRelease(t *testing.T) {
	dir := t.TempDir()

	if pid, held := HolderPID(dir); held {
		t.Fatalf("expected unlocked dir, got holder=%q", pid)
	}

	lock, err := AcquireInstanceLock(dir)
	if err != nil {
		t.Fatalf("AcquireInstanceLock: %v", err)
	}

	if pid, held := HolderPID(dir); !held || pid == "" {
		t.Fatalf("expected held lock with pid, got held=%v pid=%q", held, pid)
	}

	if _, err := AcquireInstanceLock(dir); err == nil {
		t.Fatalf("expected second AcquireInstanceLock on same dir to fail")
	}

	if err := lock.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if pid, held := HolderPID(dir); held {
		t.Fatalf("expected lock released, still held by %q", pid)
	}

	lock2, err := AcquireInstanceLock(dir)
	if err != nil {
		t.Fatalf("re-acquire after release: %v", err)
	}
	defer lock2.Release()
}

func TestSanitizedEnvStripsNestedMarkersAndShoalSecrets(t *testing.T) {
	base := []string{
		"PATH=/usr/bin:/bin",
		"CLAUDECODE=1",
		"CLAUDE_CODE_SESSION_ID=secret-session",
		"CLAUDE_CODE_ENTRYPOINT=other",
		"SHOAL_TOKEN=top-secret-bearer",
		"SHOAL_SIGNING_KEY=privkey",
		"ANTHROPIC_API_KEY=keep-provider-key",
		"CODEX_HOME=/tmp/codex-home",
	}
	got := SanitizedEnv(base, []string{"EXTRA_VAR=ok"})

	for _, forbidden := range []string{"CLAUDECODE=", "CLAUDE_CODE_SESSION_ID=", "SHOAL_TOKEN=", "SHOAL_SIGNING_KEY="} {
		for _, kv := range got {
			if strings.HasPrefix(kv, forbidden) {
				t.Fatalf("forbidden env var leaked: %s", kv)
			}
		}
	}
	for _, required := range []string{
		"PATH=/usr/bin:/bin",
		"ANTHROPIC_API_KEY=keep-provider-key",
		"CODEX_HOME=/tmp/codex-home",
		"CLAUDE_CODE_ENTRYPOINT=shoal",
		"EXTRA_VAR=ok",
	} {
		if !slices.Contains(got, required) {
			t.Fatalf("expected env var %q in %v", required, got)
		}
	}
}

func TestManagedProcessShutdownKillsTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell grandchild test uses POSIX sh")
	}
	cmd := exec.Command("sh", "-c", "sleep 30 & echo $!; wait")
	outPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	mp, err := StartManagedProcess(cmd)
	if err != nil {
		t.Fatalf("StartManagedProcess: %v", err)
	}

	buf := make([]byte, 64)
	n, err := outPipe.Read(buf)
	if err != nil {
		t.Fatalf("read grandchild pid: %v", err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(buf[:n])))
	if err != nil {
		t.Fatalf("parse grandchild pid %q: %v", string(buf[:n]), err)
	}

	if err := mp.Shutdown(300 * time.Millisecond); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	// Verify grandchild sleep process is gone.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := exec.Command("kill", "-0", strconv.Itoa(childPID)).Run(); err != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("grandchild pid %d survived managed process group shutdown", childPID)
}
