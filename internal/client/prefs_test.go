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
