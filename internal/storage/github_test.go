package storage

import (
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestSessionGitHubLinks(t *testing.T) {
	st, err := Open(t.TempDir() + "/links.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ws, err := st.AddWorkspace("repo", t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ss, err := st.CreateSession(protocol.SessionCreateParams{WorkspaceID: ws.ID, Provider: protocol.ProviderCodex})
	if err != nil {
		t.Fatal(err)
	}
	change := func(url string, remove bool) error {
		_, _, err := st.UpdateSessionValidated(protocol.SessionUpdateParams{SessionID: ss.ID, GitHub: &protocol.LinkChange{URL: url, Remove: remove}}, nil)
		return err
	}
	for _, url := range []string{"https://github.com/A/b/issues/1", "https://github.com/a/b/issues/1", "https://github.com/a/b/pull/2"} {
		if err := change(url, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, url := range []string{"https://github.com@evil.com/a/b/issues/1", "https://github.com/a/../pull/2", "https://github.com/a/b/issues/0"} {
		if change(url, false) == nil {
			t.Fatal(url)
		}
	}
	got, err := st.GetSession(ss.ID)
	if err != nil || len(got.GitHub) != 2 {
		t.Fatal(got, err)
	}
	if err := change(got.GitHub[0], true); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListSessionsByParams(protocol.SessionListParams{WorkspaceID: ws.ID, Limit: 10})
	if err != nil || len(list) != 1 || len(list[0].GitHub) != 1 || list[0].GitHub[0] != got.GitHub[1] {
		t.Fatal(list, err)
	}
}
