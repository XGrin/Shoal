package protocol

import "testing"

func TestApprovalRiskAndScope(t *testing.T) {
	for command, want := range map[string]string{
		"ls -la": RiskSafe, "git status": RiskSafe, "git status && curl example.org": RiskRisky, "go test ./...": RiskRisky,
		"rm -rf build": RiskDestructive, "git push --force-with-lease": RiskDestructive, "git reset --hard HEAD": RiskDestructive, "git push origin +main": RiskDestructive,
	} {
		got := ApprovalRisk("command", command, "")
		if got != want {
			t.Errorf("%s: %s, want %s", command, got, want)
		}
		ap := Approval{Risk: got, ApprovalOptions: ApprovalOptions{Session: true, Always: true, CanNote: true}}
		for _, scope := range []string{ScopeSession, ScopeAlways} {
			if ap.Allows(true, ApprovalAnswer{Scope: scope}) != (want != RiskDestructive) {
				t.Errorf("wrong scope %s for %s", scope, command)
			}
		}
		if ap.Allows(true, ApprovalAnswer{Note: "no"}) || !ap.Allows(false, ApprovalAnswer{Note: "no"}) || ap.Allows(false, ApprovalAnswer{Scope: ScopeAlways}) {
			t.Fatal("invalid decision validation")
		}
	}
}
