package client

import (
	"encoding/json"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestApprovalSnapshotUsesItemStatus(t *testing.T) {
	// The item carries the current lifecycle state; the payload describes the request.
	payload, err := json.Marshal(protocol.Approval{
		ID: "approval", Status: protocol.ApprovalPending, ToolName: "bash", Command: "file attachment",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		status protocol.ApprovalStatus
		want   ApprovalDecision
	}{
		{protocol.ApprovalPending, ApprovalPending},
		{protocol.ApprovalApproved, ApprovalApproved},
		{protocol.ApprovalDenied, ApprovalDenied},
		{protocol.ApprovalExpired, ApprovalExpired},
	} {
		t.Run(string(tc.status), func(t *testing.T) {
			item := convertProtocolItem(protocol.Item{
				ID: "item-approval", Kind: protocol.ItemApproval, Status: string(tc.status), Payload: payload,
			}, Host{}, Workspace{})
			if item.Approval == nil || item.Approval.Decision != tc.want {
				t.Fatalf("snapshot approval = %+v, want %s", item.Approval, tc.want)
			}
			if item.Approval.Command != "file attachment" {
				t.Fatalf("command = %q", item.Approval.Command)
			}
		})
	}
}

func TestConvertProtocolToolPreservesCategory(t *testing.T) {
	payload, err := json.Marshal(protocol.ToolPayload{
		Name:     "Edit",
		Category: "edit",
		FilePath: "internal/ui/turn_phase.go",
		Status:   "running",
	})
	if err != nil {
		t.Fatal(err)
	}
	item := convertProtocolItem(protocol.Item{
		ID: "tool-1", Kind: protocol.ItemToolCall, Payload: payload,
	}, Host{}, Workspace{})
	if item.Tool == nil {
		t.Fatal("expected tool payload")
	}
	if item.Tool.Category != "edit" || item.Tool.Name != "Edit" || item.Tool.Status != ToolRunning {
		t.Fatalf("converted tool = %+v", *item.Tool)
	}
}

func TestApprovalOptionsRequireFeature(t *testing.T) {
	ap := protocol.Approval{ApprovalOptions: protocol.ApprovalOptions{CanNote: true, Session: true}, Risk: "medium"}
	legacy := convertProtocolApproval(ap, Host{}, Workspace{})
	if legacy.CanNote || legacy.Session || legacy.Risk != RiskRisky {
		t.Fatalf("legacy: %+v", legacy)
	}
	ap.Risk = "high"
	current := convertProtocolApproval(ap, Host{Features: []string{protocol.FeatureApprovalOptions}}, Workspace{})
	if !current.CanNote || current.Risk != RiskDestructive {
		t.Fatalf("current: %+v", current)
	}
}
