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
