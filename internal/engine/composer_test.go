package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

type draftCatalog struct{ *fakeAdapter }

func (draftCatalog) Commands(context.Context, string) ([]protocol.Completion, error) {
	return []protocol.Completion{{Value: "review", Skill: true, Detail: "global"}, {Value: "shared", Skill: true, Detail: "provider"}, {Value: "help"}}, nil
}

func TestDraftAndReopenedSkillCatalog(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"project", "shared"} {
		dir := filepath.Join(root, ".agents", "skills", name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ad := draftCatalog{&fakeAdapter{provider: protocol.ProviderPi}}
	eng, err := Open(Config{DataDir: t.TempDir(), Adapters: []harness.Adapter{ad}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	ws, err := eng.AddWorkspace(protocol.WorkspaceAddParams{Name: "test", RootPath: root})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := eng.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", sess.ID} {
		for _, tc := range []struct {
			trigger, query string
			count          int
		}{{"/", "", 4}, {"$", "", 3}, {"/", "skill:rev", 1}} {
			items, err := eng.Complete(context.Background(), protocol.CompletionParams{SessionID: id, WorkspaceID: ws.ID, Provider: protocol.ProviderPi, Trigger: tc.trigger, Query: tc.query})
			if err != nil || len(items) != tc.count || items[0].Value != "review" {
				t.Fatalf("catalog %v: %v %v", tc, items, err)
			}
		}
	}
}
