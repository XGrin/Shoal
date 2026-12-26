package client

import (
	"testing"
)

func TestClassifyApprovalRiskAndBatchEligibility(t *testing.T) {
	cases := []struct {
		name     string
		ap       Approval
		wantRisk ApprovalRisk
		wantOk   bool
	}{
		{
			name:     "explicit safe pending",
			ap:       Approval{Command: "go test ./internal/ui/...", Risk: RiskSafe, Decision: ApprovalPending},
			wantRisk: RiskSafe,
			wantOk:   true,
		},
		{
			name:     "explicit risky pending never batch eligible",
			ap:       Approval{Command: "npm install foo", Risk: RiskRisky, Decision: ApprovalPending},
			wantRisk: RiskRisky,
			wantOk:   false,
		},
		{
			name:     "explicit destructive pending never batch eligible",
			ap:       Approval{Command: "rm -rf ./build/cache", Risk: RiskDestructive, Decision: ApprovalPending},
			wantRisk: RiskDestructive,
			wantOk:   false,
		},
		{
			name:     "legacy medium safe test command classified safe",
			ap:       Approval{Command: "go test ./internal/agent/...", Risk: RiskMedium, Decision: ApprovalPending},
			wantRisk: RiskSafe,
			wantOk:   true,
		},
		{
			name:     "legacy medium shell chain classified risky",
			ap:       Approval{Command: "go test ./... && rm -rf tmp", Risk: RiskMedium, Decision: ApprovalPending},
			wantRisk: RiskDestructive,
			wantOk:   false,
		},
		{
			name:     "legacy high rm command classified destructive",
			ap:       Approval{Command: "rm -rf ./build/cache", Risk: RiskHigh, Decision: ApprovalPending},
			wantRisk: RiskDestructive,
			wantOk:   false,
		},
		{
			name:     "safe already approved is not batch eligible",
			ap:       Approval{Command: "go test ./...", Risk: RiskSafe, Decision: ApprovalApproved},
			wantRisk: RiskSafe,
			wantOk:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyApprovalRisk(tc.ap); got != tc.wantRisk {
				t.Fatalf("ClassifyApprovalRisk(%+v) = %q, want %q", tc.ap, got, tc.wantRisk)
			}
			if got := IsBatchEligible(tc.ap); got != tc.wantOk {
				t.Fatalf("IsBatchEligible(%+v) = %v, want %v", tc.ap, got, tc.wantOk)
			}
		})
	}
}
