package client

import (
	"net/url"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestPrefsStoreLocalEngineAndInputPrefsCoexist(t *testing.T) {
	dir := t.TempDir()
	st := NewPrefsStore(dir)

	// Defaults when file is absent
	if got := st.Load(); !got.AutoStartOnLaunch || !got.StopOnExit {
		t.Fatalf("unexpected default LocalEnginePrefs: %+v", got)
	}
	if got := DefaultAgentPrefs(); !got.IsProviderEnabled(ProviderCodex) || !got.IsModelEnabled(ProviderCodex, "gpt-5.4") {
		t.Fatalf("unexpected default AgentPrefs: %+v", got)
	}

	// Reopen the file before updating input preferences.
	if err := st.Save(LocalEnginePrefs{AutoStartOnLaunch: false, StopOnExit: true}); err != nil {
		t.Fatalf("save local engine prefs: %v", err)
	}
	// Re-read from a fresh PrefsStore instance.
	st2 := NewPrefsStore(dir)
	le := st2.Load()
	if le.AutoStartOnLaunch || !le.StopOnExit {
		t.Fatalf("LocalEnginePrefs read back: %+v", le)
	}
	if err := st2.Save(LocalEnginePrefs{AutoStartOnLaunch: true, StopOnExit: false}); err != nil {
		t.Fatalf("resave local engine prefs: %v", err)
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

func TestAgentPrefsClone(t *testing.T) {
	ap := DefaultAgentPrefs()
	ap.DisabledProviders[string(ProviderClaude)] = true
	ap.DisabledModels[ModelPrefKey(ProviderCodex, "gpt-5.4-mini")] = true
	ap.FavoriteModels[ModelPrefKey(ProviderPi, "magpie/deepseek-v4.1-flash")] = true
	ap.CustomModels[string(ProviderCodex)] = []string{"gpt-5.4-codex"}
	ap.TitleModel = &protocol.TitleModelChoice{Provider: string(ProviderClaude), Model: "claude-haiku-4-5"}
	ap2 := ap.Clone()
	clear(ap.DisabledProviders)
	clear(ap.DisabledModels)
	clear(ap.FavoriteModels)
	ap.TitleModel.Model = "mutated"
	ap.CustomModels[string(ProviderCodex)][0] = "changed"
	if ap2.IsProviderEnabled(ProviderClaude) || !ap2.IsProviderEnabled(ProviderCodex) {
		t.Fatalf("provider enabled state mismatch: %+v", ap2)
	}
	if ap2.IsModelEnabled(ProviderCodex, "gpt-5.4-mini") || !ap2.IsModelEnabled(ProviderCodex, "gpt-5.4") {
		t.Fatalf("model enabled state mismatch: %+v", ap2)
	}
	if !ap2.IsModelFavorite(ProviderPi, "magpie/deepseek-v4.1-flash") {
		t.Fatalf("favorite model missing: %+v", ap2.FavoriteModels)
	}
	if len(ap2.CustomModels[string(ProviderCodex)]) != 1 || ap2.CustomModels[string(ProviderCodex)][0] != "gpt-5.4-codex" {
		t.Fatalf("custom models mismatch: %+v", ap2.CustomModels)
	}
	if gotProv, gotModel := ap2.TitleModelChoice(); gotProv != ProviderClaude || gotModel != "claude-haiku-4-5" {
		t.Fatalf("title model choice mismatch: got (%q, %q)", gotProv, gotModel)
	}

}

func TestSidebarPrefsDefaultsAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st := NewPrefsStore(dir)
	for _, data := range []string{`{}`, `{"sidebar":{}}`, `{"sidebar":{"ByTitle":true}}`, `{"sidebar":{"deviceFirst":false,"hideDevice":true,"projectFirst":true}}`} {
		if err := os.WriteFile(st.path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		p := st.LoadSidebar()
		if !p.ShowArchived || !p.Recent || p.SkipProject || p.HostFilter != "" {
			t.Fatalf("lost defaults %+v", p)
		}
	}
	if err := os.WriteFile(st.path, []byte(`{"sidebar":{"hideLocation":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if legacy := st.LoadSidebar(); !legacy.HideLocation || !legacy.Recent || !legacy.ShowArchived {
		t.Fatalf("expected legacy hideLocation=true with defaults preserved, got %+v", legacy)
	}
	k := SessionKey{HostID: "mac", SessionID: "one"}
	k2 := SessionKey{HostID: "mac", SessionID: "two"}
	p := SidebarPrefs{
		Expanded:     true,
		SkipProject:  true,
		HideLocation: true,
		HostFilter:   "mac",
		OpenShelves:  []string{"archived"},
		Folded:       []SidebarGroupKey{{Host: "mac", Section: "work"}},
		ReadAt:       []SidebarRead{{Key: k, At: time.Unix(456, 0).UTC()}},
		Unread:       []SessionKey{k2},
		ByCreated:    true,
		Sections:     []SidebarSection{{Name: "one", Sessions: []SessionKey{k}}},
		Snoozed:      []SidebarSnooze{{Key: k, Until: time.Unix(123, 0).UTC()}},
		Pinned:       []SessionKey{k},
	}
	if err := st.SaveSidebar(p); err != nil {
		t.Fatal(err)
	}
	p.Sections = nil
	p.Snoozed = nil
	p.Pinned = nil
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
	if err := st.SaveAppPrefs(DefaultAppPrefs()); err == nil {
		t.Fatal("expected SaveAppPrefs to fail on corrupt prefs.json")
	}
	after, err := os.ReadFile(st.path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(corrupt) {
		t.Fatalf("corrupt prefs.json was overwritten: got %q", string(after))
	}
}

func TestPrefsStoreAppPrefsRoundTripDefaultsAndCoexistence(t *testing.T) {
	dir := t.TempDir()
	st := NewPrefsStore(dir)

	// Defaults when file is absent
	def := st.LoadAppPrefs()
	if def.Theme != "system" || def.Language != "zh" || def.Zoom != 1.0 ||
		!def.RestoreLastSession || !def.WrapCodeBlocks || !def.AutoCollapseSteps ||
		!def.NotifyApproval || !def.NotifyTurnFinished || !def.NotifyError || !def.NotifySound || !def.NotifyDockBadge ||
		def.TerminalFontSize != 13 || !def.TerminalCopySelect || !def.TerminalOptionAlt ||
		def.DefaultDiffLayout != "unified" || def.DiffWrapLines {
		t.Fatalf("unexpected default AppPrefs: %+v", def)
	}

	// Partial JSON preserves boolean true defaults and sanitizes invalid values.
	partial := `{"app":{"text_size":"large","zoom":99,"terminal_font_size":4,"notify_timing":"invalid"}}`
	if err := os.WriteFile(st.path, []byte(partial), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := st.LoadAppPrefs()
	if loaded.TextSize != "large" || loaded.Zoom != 1.0 || loaded.TerminalFontSize != 13 || loaded.NotifyTiming != "background" {
		t.Fatalf("normalization failed on partial JSON: %+v", loaded)
	}
	if !loaded.RestoreLastSession || !loaded.WrapCodeBlocks || !loaded.AutoCollapseSteps || !loaded.AutoLinkGitHubCompletion || !loaded.NotifyApproval {
		t.Fatalf("boolean true defaults lost on partial JSON: %+v", loaded)
	}

	// Coexistence with other sections and full round-trip
	if err := st.SaveInputPrefs(InputPrefs{EnterToSend: false}); err != nil {
		t.Fatal(err)
	}
	custom := DefaultAppPrefs()
	custom.Theme = "dark"
	custom.Language = "en"
	custom.Zoom = 1.25
	custom.TextSize = "large"
	custom.CodeSize = "small"
	custom.ReduceMotion = "always"
	custom.AlwaysOnTop = true
	custom.RestoreLastSession = false
	custom.ConfirmQuit = true
	custom.PreventSleep = "running"
	custom.RunningSend = "steer"
	custom.RestoreOnCancel = true
	custom.AutoLinkGitHubCompletion = false
	custom.ConversationWidth = "wide"
	custom.WrapCodeBlocks = false
	custom.ThinkingDefault = "expanded"
	custom.AutoExpandTools = "failed"
	custom.AutoCollapseSteps = false
	custom.DefaultAgent = string(ProviderCodex)
	custom.DefaultPermission = string(PermWorkspaceWrite)
	custom.DefaultWorkspace = "remember"
	custom.LastWorkspaceModes = map[string]string{"local\x00ws1": "worktree"}
	custom.AllowedLinkHosts = []string{"docs.example.org", "localhost:8080"}
	custom.NotifyTiming = "always"
	custom.NotifyApproval = false
	custom.NotifyTurnFinished = true
	custom.NotifyError = false
	custom.NotifySound = false
	custom.NotifyDockBadge = false
	custom.TerminalFontFamily = "JetBrains Mono"
	custom.TerminalFontSize = 15
	custom.TerminalCopySelect = false
	custom.TerminalOptionAlt = false
	custom.DefaultDiffLayout = "split"
	custom.DiffWrapLines = true

	if err := st.SaveAppPrefs(custom); err != nil {
		t.Fatalf("save app prefs: %v", err)
	}
	st2 := NewPrefsStore(dir)
	got := st2.LoadAppPrefs()
	if !reflect.DeepEqual(got, custom) {
		t.Fatalf("round-trip mismatch:\ngot  %+v\nwant %+v", got, custom)
	}
	if in := st2.LoadInputPrefs(); in.EnterToSend {
		t.Fatalf("SaveAppPrefs clobbered InputPrefs: %+v", in)
	}
}

func TestAllowedLinkHostsNormalizationAndClone(t *testing.T) {
	p := DefaultAppPrefs()
	p.AllowedLinkHosts = []string{
		"  Example.ORG. ",
		"example.org",
		"LOCALHOST:3000",
		"bad host/path",
		"user@evil.org",
		"[::1]:8443",
		"::1",
		"",
	}
	norm := p.Normalized()
	want := []string{"::1", "[::1]:8443", "example.org", "localhost:3000"}
	if !slices.Equal(norm.AllowedLinkHosts, want) {
		t.Fatalf("normalized hosts = %v, want %v", norm.AllowedLinkHosts, want)
	}
	cp := norm.Clone()
	cp.AllowedLinkHosts[0] = "mutated.test"
	if norm.AllowedLinkHosts[0] != "::1" {
		t.Fatalf("Clone did not isolate AllowedLinkHosts: %v", norm.AllowedLinkHosts)
	}

	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"https://Example.ORG/a", "example.org"},
		{"https://example.org:443/a", "example.org"},
		{"http://example.org:80/a", "example.org"},
		{"https://example.org:8443/a", "example.org:8443"},
		{"http://localhost:3000/a", "localhost:3000"},
		{"https://[::1]/a", "::1"},
		{"https://[::1]:8443/a", "[::1]:8443"},
	} {
		u, err := url.Parse(tc.raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := NormalizeLinkHost(u); got != tc.want {
			t.Errorf("NormalizeLinkHost(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestSplitLayoutPrefsRoundTripAndNormalization(t *testing.T) {
	dir := t.TempDir()
	st := NewPrefsStore(dir)

	p := DefaultAppPrefs()
	if !p.RestoreSplitLayout {
		t.Fatalf("expected RestoreSplitLayout default true")
	}
	p.SplitLayout = &SplitLayoutState{
		FocusedID: "pane-2",
		Root: &SplitNode{
			ID:    "split-1",
			Axis:  SplitRow,
			Ratio: 0.6,
			First: &SplitNode{
				ID:      "pane-1",
				Session: &SessionKey{HostID: "local", SessionID: "s1"},
			},
			Second: &SplitNode{
				ID:    "split-2",
				Axis:  SplitCol,
				Ratio: 0.4,
				First: &SplitNode{
					ID:      "pane-2",
					Session: &SessionKey{HostID: "local", SessionID: "s2"},
				},
				Second: &SplitNode{
					ID:      "pane-3",
					Session: &SessionKey{HostID: "local", SessionID: "s3"},
				},
			},
		},
	}
	if err := st.SaveAppPrefs(p); err != nil {
		t.Fatalf("SaveAppPrefs: %v", err)
	}
	got := NewPrefsStore(dir).LoadAppPrefs()
	if !reflect.DeepEqual(got.SplitLayout, p.SplitLayout) {
		t.Fatalf("SplitLayout round-trip mismatch:\ngot  %+v\nwant %+v", got.SplitLayout, p.SplitLayout)
	}

	// Clone must isolate nested pointers.
	cp := got.Clone()
	cp.SplitLayout.Root.First.Session.SessionID = "mutated"
	if got.SplitLayout.Root.First.Session.SessionID != "s1" {
		t.Fatalf("Clone did not isolate SplitLayout leaf session")
	}

	// Normalization clamps invalid ratios, fixes missing FocusedID, and caps leaves at MaxSplitPanes (9).
	var deep *SplitNode
	for i := 0; i < 12; i++ {
		leaf := &SplitNode{
			ID:      "p" + string(rune('a'+i)),
			Session: &SessionKey{HostID: "local", SessionID: "s"},
		}
		if deep == nil {
			deep = leaf
		} else {
			deep = &SplitNode{
				ID:     "b" + string(rune('a'+i)),
				Axis:   SplitRow,
				Ratio:  9.9,
				First:  deep,
				Second: leaf,
			}
		}
	}
	norm := (&SplitLayoutState{Root: deep, FocusedID: "missing"}).Normalized()
	if norm == nil || norm.Root == nil {
		t.Fatalf("expected normalized split layout")
	}
	var countLeaves func(*SplitNode) int
	countLeaves = func(n *SplitNode) int {
		if n == nil {
			return 0
		}
		if n.Axis == SplitRow || n.Axis == SplitCol {
			if n.Ratio != 0.5 {
				t.Errorf("expected out-of-range ratio clamped to 0.5, got %v", n.Ratio)
			}
			return countLeaves(n.First) + countLeaves(n.Second)
		}
		return 1
	}
	if n := countLeaves(norm.Root); n != MaxSplitPanes {
		t.Fatalf("expected leaf count capped at %d, got %d", MaxSplitPanes, n)
	}
	if norm.FocusedID != "pa" {
		t.Fatalf("expected fallback FocusedID 'pa', got %q", norm.FocusedID)
	}
}

func TestAppPrefsKeybindingsNormalizationAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st := NewPrefsStore(dir)

	// Legacy JSON without keybindings field loads cleanly with nil Keybindings.
	if err := os.WriteFile(st.path, []byte(`{"app":{"theme":"dark"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	legacy := st.LoadAppPrefs()
	if legacy.Theme != "dark" || legacy.Keybindings != nil {
		t.Fatalf("unexpected legacy load: theme=%q keybindings=%+v", legacy.Theme, legacy.Keybindings)
	}

	// Normalization canonicalizes modifier order, rejects invalid entries, and drops duplicate values deterministically.
	p := DefaultAppPrefs()
	p.Keybindings = map[string]string{
		"search":         "Shift+Cmd+P",
		"find":           "cmd+shift+p", // duplicate of "search" (after "find" < "search" alphabetically, "find" wins)
		"new_session":    "  ALT+Cmd+N ",
		"toggle_sidebar": "f6",
		"bad_plain":      "k",
		"bad_shift_only": "shift+k",
		"bad_mod_only":   "cmd+",
		"bad_escape":     "cmd+escape",
		"bad_unknown":    "cmd+notakey",
		"   ":            "cmd+j",
	}
	norm := p.Normalized()
	want := map[string]string{
		"find":           "cmd+shift+p",
		"new_session":    "cmd+alt+n",
		"toggle_sidebar": "f6",
	}
	if !reflect.DeepEqual(norm.Keybindings, want) {
		t.Fatalf("normalized Keybindings = %+v, want %+v", norm.Keybindings, want)
	}

	// Clone deep-copies Keybindings.
	cp := norm.Clone()
	cp.Keybindings["find"] = "cmd+l"
	if norm.Keybindings["find"] != "cmd+shift+p" {
		t.Fatalf("Clone did not isolate Keybindings: %+v", norm.Keybindings)
	}

	// JSON round-trip via PrefsStore.
	if err := st.SaveAppPrefs(norm); err != nil {
		t.Fatalf("SaveAppPrefs: %v", err)
	}
	reloaded := NewPrefsStore(dir).LoadAppPrefs()
	if !reflect.DeepEqual(reloaded.Keybindings, want) {
		t.Fatalf("reloaded Keybindings = %+v, want %+v", reloaded.Keybindings, want)
	}

	// Empty/invalid-only Keybindings normalizes to nil.
	empty := DefaultAppPrefs()
	empty.Keybindings = map[string]string{"bad": "a"}
	if got := empty.Normalized().Keybindings; got != nil {
		t.Fatalf("expected nil Keybindings when all entries invalid, got %+v", got)
	}
}
