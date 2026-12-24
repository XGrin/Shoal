package pi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestPiSteer(t *testing.T) {
	ad := fakePiAdapter(t)
	if !ad.StaticCapabilities().Steering {
		t.Fatal("Pi StaticCapabilities().Steering must be true")
	}

	steerLog := filepath.Join(t.TempDir(), "pi-steer.json")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sess, err := ad.Start(ctx, harness.StartOptions{
		CWD:            t.TempDir(),
		PermissionMode: protocol.PermAsk,
		ExtraEnv:       []string{"GO_WANT_FAKE_PI=1", "FAKE_PI_STEER_LOG=" + steerLog},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()

	steerable, ok := sess.(harness.SteerableSession)
	if !ok {
		t.Fatal("Pi session must implement harness.SteerableSession")
	}

	// Steering while idle returns SteerPromptRequired without error.
	outcome, err := steerable.Steer(ctx, harness.PromptInput{Text: "idle steer"})
	if err != nil || outcome != harness.SteerPromptRequired {
		t.Fatalf("Steer(idle) = (%q, %v), want (%q, nil)", outcome, err, harness.SteerPromptRequired)
	}

	if err := sess.Prompt(ctx, harness.PromptInput{Text: "steer-me"}); err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	var firstItemID string
	for ev := range sess.Events() {
		if ev.Kind == harness.EventMessageDelta {
			firstItemID = ev.ItemID
			break
		}
	}

	outcome, err = steerable.Steer(ctx, harness.PromptInput{
		Text: "switch to engine tests",
		Images: []protocol.Attachment{
			{Name: "pic.png", MIME: "image/png", Data: []byte("imgbytes")},
		},
	})
	if err != nil || outcome != harness.SteerInjected {
		t.Fatalf("Steer(active) = (%q, %v), want (%q, nil)", outcome, err, harness.SteerInjected)
	}

	raw, err := os.ReadFile(steerLog)
	if err != nil {
		t.Fatalf("read pi steer log: %v", err)
	}
	var logged struct {
		Type    string           `json:"type"`
		Message string           `json:"message"`
		Images  []map[string]any `json:"images"`
	}
	if err := json.Unmarshal(raw, &logged); err != nil {
		t.Fatalf("unmarshal pi steer log: %v", err)
	}
	if logged.Type != "steer" || logged.Message != "switch to engine tests" || len(logged.Images) != 1 {
		t.Fatalf("unexpected pi steer payload: %+v", logged)
	}
	if logged.Images[0]["type"] != "image" || logged.Images[0]["mimeType"] != "image/png" {
		t.Fatalf("unexpected pi steer image: %+v", logged.Images[0])
	}

	var secondItemID string
	var completed bool
	for ev := range sess.Events() {
		if ev.Kind == harness.EventMessageCompleted && ev.Text == "steered reply" {
			secondItemID = ev.ItemID
		}
		if ev.Kind == harness.EventTurnCompleted {
			completed = true
			break
		}
	}
	if !completed {
		t.Fatal("expected EventTurnCompleted after Pi steer")
	}
	if secondItemID == "" || secondItemID == firstItemID {
		t.Fatalf("expected steered assistant reply to use a new item ID (first=%q second=%q)", firstItemID, secondItemID)
	}

	// After agent_end, steering returns SteerPromptRequired.
	outcome, err = steerable.Steer(ctx, harness.PromptInput{Text: "after end"})
	if err != nil || outcome != harness.SteerPromptRequired {
		t.Fatalf("Steer(after end) = (%q, %v), want (%q, nil)", outcome, err, harness.SteerPromptRequired)
	}
}
