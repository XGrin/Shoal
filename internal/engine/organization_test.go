package engine

import (
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestOrganizationRestartSweepAndDelete(t *testing.T) {
	dir := t.TempDir()
	open := func() *Engine {
		e, err := Open(Config{DataDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := open()
	ws, err := e.Store().AddWorkspace("work", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	create := func() string {
		s, err := e.Store().CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi})
		if err != nil {
			t.Fatal(err)
		}
		return s.ID
	}
	pin, sleep, idle := create(), create(), create()
	now := time.Now()
	o := protocol.Organization{ArchiveAfterDays: 1, Pinned: []string{pin}, Snoozed: map[string]time.Time{sleep: now.Add(72 * time.Hour)}, Groups: []protocol.SessionGroup{{Name: "group", Sessions: []string{idle}}}}
	if _, err = e.SetOrganization(o); err != nil {
		t.Fatal(err)
	}
	orphan := create()
	o, err = e.Organization()
	if err != nil {
		t.Fatal(err)
	}
	o.Archived = []string{orphan}
	if _, err = e.SetOrganization(o); err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.Store().DeleteSessionTreeWithCWDs(orphan); err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open()
	defer e.Close()
	if err = e.sweepOrganization(now.Add(48*time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	got, err := e.Organization()
	if err != nil || len(got.Pinned) != 1 || got.Pinned[0] != pin || len(got.Archived) != 1 || got.Archived[0] != idle || len(got.Groups) != 1 || len(got.Groups[0].Sessions) != 0 || len(got.Snoozed) != 1 {
		t.Fatalf("sweep: %+v %v", got, err)
	}
	if err = e.DeleteSession(idle); err != nil {
		t.Fatal(err)
	}
	if err = e.sweepOrganization(now.Add(96*time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	got, err = e.Organization()
	if err != nil || len(got.Snoozed) != 0 || len(got.Archived) != 1 || got.Archived[0] != sleep {
		t.Fatalf("wake: %+v %v", got, err)
	}
}
