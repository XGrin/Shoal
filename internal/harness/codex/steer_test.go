package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestIsCodexTurnEndedSteerErr(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{errors.New("expected active turn id `turn-1` but found `turn-2` (code -32600)"), true},
		{errors.New("no active turn to steer (code -32600)"), true},
		{errors.New("no active turn to steer (code -32603)"), false},
		{errors.New("invalid params (code -32600)"), false},
		{nil, false},
	}
	for _, tc := range cases {
		if got := isCodexTurnEndedSteerErr(tc.err); got != tc.want {
			t.Fatalf("isCodexTurnEndedSteerErr(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestCodexSteer(t *testing.T) {
	ad := fakeCodexAdapter(t)
	if !ad.StaticCapabilities().Steering {
		t.Fatal("Codex StaticCapabilities().Steering must be true")
	}

	steerLog := filepath.Join(t.TempDir(), "steer.json")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sess, err := ad.Start(ctx, harness.StartOptions{
		CWD:            t.TempDir(),
		PermissionMode: protocol.PermAsk,
		ExtraEnv:       []string{"GO_WANT_FAKE_CODEX=1", "FAKE_CODEX_STEER_LOG=" + steerLog},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()

	steerable, ok := sess.(harness.SteerableSession)
	if !ok {
		t.Fatal("Codex session must implement harness.SteerableSession")
	}

	// Steering while idle returns SteerPromptRequired without error.
	outcome, err := steerable.Steer(ctx, harness.PromptInput{Text: "idle steer"})
	if err != nil || outcome != harness.SteerPromptRequired {
		t.Fatalf("Steer(idle) = (%q, %v), want (%q, nil)", outcome, err, harness.SteerPromptRequired)
	}

	if err := sess.Prompt(ctx, harness.PromptInput{Text: "steer-me"}); err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	// Wait until the first delta arrives so the turn is actively running.
	for ev := range sess.Events() {
		if ev.Kind == harness.EventMessageDelta {
			break
		}
	}

	outcome, err = steerable.Steer(ctx, harness.PromptInput{
		Text: "focus on internal/engine",
		Images: []protocol.Attachment{
			{Name: "shot.png", MIME: "image/png", Data: []byte("pngdata")},
		},
	})
	if err != nil || outcome != harness.SteerInjected {
		t.Fatalf("Steer(active) = (%q, %v), want (%q, nil)", outcome, err, harness.SteerInjected)
	}

	raw, err := os.ReadFile(steerLog)
	if err != nil {
		t.Fatalf("read steer log: %v", err)
	}
	var logged struct {
		ThreadID       string           `json:"threadId"`
		ExpectedTurnID string           `json:"expectedTurnId"`
		Input          []map[string]any `json:"input"`
	}
	if err := json.Unmarshal(raw, &logged); err != nil {
		t.Fatalf("unmarshal steer log: %v", err)
	}
	if logged.ThreadID != "th-1" || logged.ExpectedTurnID != "turn-1" {
		t.Fatalf("unexpected steer target: %+v", logged)
	}
	if len(logged.Input) != 2 || logged.Input[0]["type"] != "text" || logged.Input[0]["text"] != "focus on internal/engine" {
		t.Fatalf("unexpected steer text block: %+v", logged.Input)
	}
	imgURL, _ := logged.Input[1]["url"].(string)
	if logged.Input[1]["type"] != "image" || !strings.HasPrefix(imgURL, "data:image/png;base64,") {
		t.Fatalf("unexpected steer image block: %+v", logged.Input[1])
	}

	// Wait for the steered turn to complete.
	var completed bool
	for ev := range sess.Events() {
		if ev.Kind == harness.EventTurnCompleted {
			completed = true
			break
		}
	}
	if !completed {
		t.Fatal("expected EventTurnCompleted after steer")
	}

	// After completion, steering returns SteerPromptRequired.
	outcome, err = steerable.Steer(ctx, harness.PromptInput{Text: "after completion"})
	if err != nil || outcome != harness.SteerPromptRequired {
		t.Fatalf("Steer(after completion) = (%q, %v), want (%q, nil)", outcome, err, harness.SteerPromptRequired)
	}
}

func TestCodexSteerTurnIDReadyTimeoutReturnsPromptRequired(t *testing.T) {
	s := &session{
		threadID:    "th-timeout",
		turnActive:  true,
		turnIDReady: make(chan struct{}),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	outcome, err := s.Steer(ctx, harness.PromptInput{Text: "early steer"})
	if err != nil || outcome != harness.SteerPromptRequired {
		t.Fatalf("Steer(turnIDReady timeout) = (%q, %v), want (%q, nil)", outcome, err, harness.SteerPromptRequired)
	}
}
