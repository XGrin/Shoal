package client

import (
	"os"
	"reflect"
	"testing"
	"time"
)

func TestPrefsStoreLocalEngineAndAgentPrefsCoexist(t *testing.T) {
	dir := t.TempDir()
	st := NewPrefsStore(dir)

	// Defaults when file is absent
	if got := st.Load(); !got.AutoStartOnLaunch || !got.StopOnExit {
		t.Fatalf("unexpected default LocalEnginePrefs: %+v", got)
	}
	if got := st.LoadAgentPrefs(); !got.IsProviderEnabled(ProviderCodex) || !got.IsModelEnabled(ProviderCodex, "gpt-5.4") {
		t.Fatalf("unexpected default AgentPrefs: %+v", got)
	}

	// Save LocalEnginePrefs first, then AgentPrefs; neither must clobber the other.
	if err := st.Save(LocalEnginePrefs{AutoStartOnLaunch: false, StopOnExit: true}); err != nil {
		t.Fatalf("save local engine prefs: %v", err)
	}
	ap := DefaultAgentPrefs()
	ap.DisabledProviders[string(ProviderClaude)] = true
	ap.DisabledModels[ModelPrefKey(ProviderCodex, "gpt-5.4-mini")] = true
	ap.FavoriteModels[ModelPrefKey(ProviderPi, "magpie/deepseek-v4.1-flash")] = true
	ap.CustomModels[string(ProviderCodex)] = []string{"gpt-5.4-codex"}
	if err := st.SaveAgentPrefs(ap); err != nil {
		t.Fatalf("save agent prefs: %v", err)
	}

	// Re-read from a fresh PrefsStore instance.
	st2 := NewPrefsStore(dir)
	le := st2.Load()
	if le.AutoStartOnLaunch || !le.StopOnExit {
		t.Fatalf("LocalEnginePrefs clobbered after SaveAgentPrefs: %+v", le)
	}
	ap2 := st2.LoadAgentPrefs()
	if ap2.IsProviderEnabled(ProviderClaude) || !ap2.IsProviderEnabled(ProviderCodex) {
		t.Fatalf("provider enabled state mismatch: %+v", ap2)
	}
	if ap2.IsModelEnabled(ProviderCodex, "gpt-5.4-mini") || !ap2.IsModelEnabled(ProviderCodex, "gpt-5.4") {
		t.Fatalf("model enabled state mismatch: %+v", ap2)
	}
	if !ap2.IsModelFavorite(ProviderPi, "magpie/deepseek-v4.1-flash") {
		t.Fatalf("favorite model not persisted: %+v", ap2.FavoriteModels)
	}
	if len(ap2.CustomModels[string(ProviderCodex)]) != 1 || ap2.CustomModels[string(ProviderCodex)][0] != "gpt-5.4-codex" {
		t.Fatalf("custom models mismatch: %+v", ap2.CustomModels)
	}

	// Saving LocalEnginePrefs again must preserve AgentPrefs.
	if err := st2.Save(LocalEnginePrefs{AutoStartOnLaunch: true, StopOnExit: false}); err != nil {
		t.Fatalf("resave local engine prefs: %v", err)
	}
	ap3 := st2.LoadAgentPrefs()
	if ap3.IsProviderEnabled(ProviderClaude) || len(ap3.CustomModels[string(ProviderCodex)]) != 1 {
		t.Fatalf("AgentPrefs clobbered after Save: %+v", ap3)
	}

	// InputPrefs defaults to EnterToSend=true and persists independently of other sections.
	if in := st2.LoadInputPrefs(); !in.EnterToSend {
		t.Fatalf("expected default EnterToSend=true, got %+v", in)
	}
	if err := st2.SaveInputPrefs(InputPrefs{EnterToSend: false}); err != nil {
		t.Fatalf("save input prefs: %v", err)
	}
	st3 := NewPrefsStore(dir)
	if in := st3.LoadInputPrefs(); in.EnterToSend {
		t.Fatalf("expected persisted EnterToSend=false, got %+v", in)
	}
	if le := st3.Load(); !le.AutoStartOnLaunch || le.StopOnExit {
		t.Fatalf("LocalEnginePrefs clobbered after SaveInputPrefs: %+v", le)
	}
}

func TestSidebarPrefsDefaultsAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st := NewPrefsStore(dir)
	for _, data := range []string{`{}`, `{"sidebar":{}}`, `{"sidebar":{"ByTitle":true}}`} {
		if err := os.WriteFile(st.path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		p := st.LoadSidebar()
		if !p.ShowArchived || !p.Recent {
			t.Fatalf("lost defaults %+v", p)
		}
	}
	k := SessionKey{HostID: "mac", SessionID: "one"}
	p := SidebarPrefs{Expanded: true, ByCreated: true, Sections: []SidebarSection{{Name: "one", Sessions: []SessionKey{k}}}, Snoozed: []SidebarSnooze{{Key: k, Until: time.Unix(123, 0).UTC()}}, Pinned: []SessionKey{k}}
	if err := st.SaveSidebar(p); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAgentPrefs(DefaultAgentPrefs()); err != nil {
		t.Fatal(err)
	}
	if got := NewPrefsStore(dir).LoadSidebar(); !reflect.DeepEqual(got, p) {
		t.Fatalf("prefs %+v", got)
	}
}

func TestPrefsStoreLastSessionRoundTripAndCoexistence(t *testing.T) {
	dir := t.TempDir()
	st := NewPrefsStore(dir)

	if got := st.LoadLastSession(); got != (SessionKey{}) {
		t.Fatalf("expected empty default last session, got %+v", got)
	}

	if err := st.Save(LocalEnginePrefs{AutoStartOnLaunch: false, StopOnExit: true}); err != nil {
		t.Fatalf("save local engine prefs: %v", err)
	}
	if err := st.SaveInputPrefs(InputPrefs{EnterToSend: false}); err != nil {
		t.Fatalf("save input prefs: %v", err)
	}

	want := SessionKey{HostID: "remote-1", SessionID: "sess-older"}
	if err := st.SaveLastSession(want); err != nil {
		t.Fatalf("save last session: %v", err)
	}

	st2 := NewPrefsStore(dir)
	if got := st2.LoadLastSession(); got != want {
		t.Fatalf("reloaded last session = %+v, want %+v", got, want)
	}
	if le := st2.Load(); le.AutoStartOnLaunch || !le.StopOnExit {
		t.Fatalf("LocalEnginePrefs clobbered by SaveLastSession: %+v", le)
	}
	if in := st2.LoadInputPrefs(); in.EnterToSend {
		t.Fatalf("InputPrefs clobbered by SaveLastSession: %+v", in)
	}

	// Saving another section preserves last_session.
	if err := st2.SaveSidebar(SidebarPrefs{Expanded: true}); err != nil {
		t.Fatalf("save sidebar prefs: %v", err)
	}
	if got := NewPrefsStore(dir).LoadLastSession(); got != want {
		t.Fatalf("last session clobbered by SaveSidebar: %+v", got)
	}

	// Clearing with an empty key removes last_session without clobbering other sections.
	if err := st2.SaveLastSession(SessionKey{}); err != nil {
		t.Fatalf("clear last session: %v", err)
	}
	st3 := NewPrefsStore(dir)
	if got := st3.LoadLastSession(); got != (SessionKey{}) {
		t.Fatalf("expected cleared last session, got %+v", got)
	}
	if !st3.LoadSidebar().Expanded {
		t.Fatalf("SidebarPrefs clobbered by clearing last session")
	}
}

func TestPrefsStoreCorruptFileFailClosed(t *testing.T) {
	dir := t.TempDir()
	st := NewPrefsStore(dir)
	corrupt := []byte(`{"sidebar":{"expanded":true}, "broken":`)
	if err := os.WriteFile(st.path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}

	// Loads fall back safely to defaults on corrupt JSON.
	if got := st.LoadLastSession(); got != (SessionKey{}) {
		t.Fatalf("expected empty last session on corrupt file, got %+v", got)
	}
	if got := st.Load(); !got.AutoStartOnLaunch || !got.StopOnExit {
		t.Fatalf("expected default LocalEnginePrefs on corrupt file, got %+v", got)
	}

	// Saves fail closed and do not clobber the existing file.
	if err := st.SaveLastSession(SessionKey{HostID: "local", SessionID: "s1"}); err == nil {
		t.Fatal("expected SaveLastSession to fail on corrupt prefs.json")
	}
	if err := st.Save(LocalEnginePrefs{AutoStartOnLaunch: false, StopOnExit: false}); err == nil {
		t.Fatal("expected Save to fail on corrupt prefs.json")
	}
	if err := st.SaveSidebar(SidebarPrefs{Expanded: false}); err == nil {
		t.Fatal("expected SaveSidebar to fail on corrupt prefs.json")
	}
	after, err := os.ReadFile(st.path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(corrupt) {
		t.Fatalf("corrupt prefs.json was overwritten: got %q", string(after))
	}
}
