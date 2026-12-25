package ui

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/XGrin/Shoal/internal/client"
	myui "github.com/egoist/mygo/ui"
)

// readinessTestClient wraps a client.Client with configurable hosts, workspaces,
// and call counters for CreateSession / CreateSessionAt / CreateSessionAsync / SendMessage.
type readinessTestClient struct {
	client.Client
	hosts          []client.Host
	workspaces     map[string][]client.Workspace
	sessions       map[string][]client.Session
	createCalls    atomic.Int32
	createAtCalls  atomic.Int32
	createAsyncCnt atomic.Int32
	sendCalls      atomic.Int32
}

func (c *readinessTestClient) Hosts() []client.Host {
	return append([]client.Host(nil), c.hosts...)
}

func (c *readinessTestClient) Workspaces(hostID string) []client.Workspace {
	return append([]client.Workspace(nil), c.workspaces[hostID]...)
}

func (c *readinessTestClient) Sessions(hostID, _ string) []client.Session {
	return append([]client.Session(nil), c.sessions[hostID]...)
}

func (c *readinessTestClient) CreateSession(ctx context.Context, hostID, workspaceID string, provider client.Provider, model string) (client.Session, error) {
	c.createCalls.Add(1)
	return c.Client.CreateSession(ctx, hostID, workspaceID, provider, model)
}

func (c *readinessTestClient) CreateSessionAt(ctx context.Context, hostID, workspaceID string, provider client.Provider, model string, location client.SessionLocation) (client.Session, error) {
	c.createAtCalls.Add(1)
	if mgr, ok := c.Client.(client.SessionLocationManager); ok {
		return mgr.CreateSessionAt(ctx, hostID, workspaceID, provider, model, location)
	}
	return c.Client.CreateSession(ctx, hostID, workspaceID, provider, model)
}

func (c *readinessTestClient) CreateSessionAsync(ctx context.Context, hostID, workspaceID string, provider client.Provider, model string, location client.SessionLocation, permission client.PermissionMode, onDone func(client.Session, []client.Item, []client.DiffFile, error)) {
	c.createAsyncCnt.Add(1)
	if onDone != nil {
		onDone(client.Session{}, nil, nil, client.ErrProviderUnavailable)
	}
}

func (c *readinessTestClient) SendMessage(ctx context.Context, key client.SessionKey, text string, opts client.SendOptions) error {
	c.sendCalls.Add(1)
	return c.Client.SendMessage(ctx, key, text, opts)
}

func (c *readinessTestClient) totalCreateCalls() int32 {
	return c.createCalls.Load() + c.createAtCalls.Load() + c.createAsyncCnt.Load()
}

func TestZeroProjectQuickChatEntry(t *testing.T) {
	base := client.NewMockClient(client.MockOptions{})
	readyProviders := []client.ProviderCapability{{
		Provider:     client.ProviderCodex,
		Available:    true,
		ModelCatalog: []client.ModelInfo{{ID: "gpt-5.4", DisplayName: "GPT-5.4", IsDefault: true}},
	}}
	c := &readinessTestClient{
		Client: base,
		hosts: []client.Host{{
			ID:        "local",
			Name:      "Local",
			Kind:      client.HostLocal,
			ConnState: client.ConnConnected,
			Providers: readyProviders,
		}},
		workspaces: map[string][]client.Workspace{},
		sessions:   map[string][]client.Session{},
	}

	app := NewApp(c, Options{Theme: ThemeLight, Lang: LangEN})
	tt := newUITester(t, app.View, 1200, 800)
	defer tt.Close()
	settleFrames(tt)

	// Connected host with zero workspaces and NoProject==false shows both Add project and Start chat without project.
	if !tt.HasText("Add project") {
		t.Fatalf("expected Add project button in zero-project empty state; texts=%q", tt.Texts())
	}
	if !tt.HasText("Start chat without project") {
		t.Fatalf("expected Start chat without project button in zero-project empty state; texts=%q", tt.Texts())
	}
	// Host has a ready agent, so the missing-agent notice must not appear.
	if tt.HasText("Configure Agents…") {
		t.Fatalf("unexpected Configure Agents notice when host has ready agent; texts=%q", tt.Texts())
	}

	// Clicking Start chat without project switches to NoProject mode and opens centered composer.
	if err := tt.Click("Start chat without project"); err != nil {
		t.Fatalf("click Start chat without project: %v", err)
	}
	settleFrames(tt)

	if !app.draftLocation.Peek().NoProject {
		t.Fatalf("expected draftLocation.NoProject=true after clicking Start chat without project")
	}
	if app.composerEl == nil || !app.composerEl.Valid() {
		t.Fatalf("expected centered composer to be mounted in NoProject mode")
	}
	if !tt.HasText("No project") {
		t.Fatalf("expected location selector to display No project; texts=%q", tt.Texts())
	}
	assertNoReactiveViolations(t, tt)
}

func TestAgentReadinessGuardEmptyStateAndComposer(t *testing.T) {
	base := client.NewMockClient(client.MockOptions{})
	unavailableProviders := []client.ProviderCapability{
		{Provider: client.ProviderCodex, Available: false},
		{Provider: client.ProviderClaude, Available: false},
		{Provider: client.ProviderPi, Available: false},
	}
	c := &readinessTestClient{
		Client: base,
		hosts: []client.Host{{
			ID:        "local",
			Name:      "Local",
			Kind:      client.HostLocal,
			ConnState: client.ConnConnected,
			Providers: unavailableProviders,
		}},
		workspaces: map[string][]client.Workspace{},
		sessions:   map[string][]client.Session{},
	}

	app := NewApp(c, Options{Theme: ThemeLight, Lang: LangEN})
	tt := newUITester(t, app.View, 1200, 800)
	defer tt.Close()
	settleFrames(tt)

	// Zero-project empty state shows the quiet readiness notice and Configure Agents… button.
	if !tt.HasText("No coding agent ready on Local") || !tt.HasText("Configure Agents…") {
		t.Fatalf("expected quiet readiness notice in zero-project empty state; texts=%q", tt.Texts())
	}

	// Enter NoProject composer via quick-chat button.
	if err := tt.Click("Start chat without project"); err != nil {
		t.Fatalf("click Start chat without project: %v", err)
	}
	settleFrames(tt)

	// Composer also shows the quiet inline readiness notice with Configure Agents… button.
	if !tt.HasText("No coding agent ready on Local") || !tt.HasText("Configure Agents…") {
		t.Fatalf("expected quiet readiness notice in composer; texts=%q", tt.Texts())
	}

	// Type a prompt into the composer; Send button must remain disabled.
	app.draft.Set("Explain this repository")
	settleFrames(tt)

	sendBtns := queuedControls(t, tt, "Send")
	if len(sendBtns) != 1 {
		t.Fatalf("expected 1 Send button in composer, got %d; texts=%q", len(sendBtns), tt.Texts())
	}
	if !sendBtns[0].Disabled {
		t.Fatalf("expected Send button disabled when no coding agent is ready")
	}

	// Focus composer and press Enter and Cmd+Enter under both enterToSend settings:
	// none of CreateSessionAsync, CreateSessionAt, or CreateSession may be called.
	app.composerEl.Focus()
	settleFrames(tt)

	app.enterToSend.Set(true)
	settleFrames(tt)
	tt.Key(0, myui.KeyEnter)
	tt.Key(myui.Cmd, myui.KeyEnter)
	settleFrames(tt)

	app.enterToSend.Set(false)
	settleFrames(tt)
	tt.Key(myui.Cmd, myui.KeyEnter)
	tt.Key(0, myui.KeyEnter)
	settleFrames(tt)

	if got := c.totalCreateCalls(); got != 0 {
		t.Fatalf("expected 0 session creation calls when no agent is ready, got %d", got)
	}
	if got := c.sendCalls.Load(); got != 0 {
		t.Fatalf("expected 0 SendMessage calls when no agent is ready, got %d", got)
	}
	if !strings.Contains(app.draft.Peek(), "Explain this repository") {
		t.Fatalf("expected draft preserved when send is blocked, got %q", app.draft.Peek())
	}

	// Clicking Configure Agents… opens the Agents settings section.
	if err := tt.Click("Configure Agents…"); err != nil {
		t.Fatalf("click Configure Agents…: %v", err)
	}
	settleFrames(tt)

	if !app.settingsOpen.Peek() || app.settingsSection.Peek() != settingsSecProviders {
		t.Fatalf("expected Configure Agents… to open settingsSecProviders, got open=%v section=%d",
			app.settingsOpen.Peek(), app.settingsSection.Peek())
	}
	assertNoReactiveViolations(t, tt)
}

func TestAgentReadinessHelperDisabledProvidersAndModels(t *testing.T) {
	h := client.Host{
		ID:        "local",
		Name:      "Local",
		ConnState: client.ConnConnected,
		Providers: []client.ProviderCapability{{
			Provider:  client.ProviderCodex,
			Available: true,
			ModelCatalog: []client.ModelInfo{
				{ID: "gpt-5.4", DisplayName: "GPT-5.4", IsDefault: true},
			},
		}},
	}

	prefs := client.DefaultAgentPrefs()
	if !hostHasReadyAgent(h, prefs) {
		t.Fatal("expected hostHasReadyAgent=true with available enabled provider and model")
	}

	// Disabling the only available provider marks host not ready.
	prefs.DisabledProviders[string(client.ProviderCodex)] = true
	if hostHasReadyAgent(h, prefs) {
		t.Fatal("expected hostHasReadyAgent=false when all available providers are disabled")
	}

	// Re-enabling provider but disabling its only model still marks host not ready.
	delete(prefs.DisabledProviders, string(client.ProviderCodex))
	prefs.DisabledModels[client.ModelPrefKey(client.ProviderCodex, "gpt-5.4")] = true
	if hostHasReadyAgent(h, prefs) {
		t.Fatal("expected hostHasReadyAgent=false when all models of available provider are disabled")
	}

	// Re-enabling the model restores readiness.
	delete(prefs.DisabledModels, client.ModelPrefKey(client.ProviderCodex, "gpt-5.4"))
	if !hostHasReadyAgent(h, prefs) {
		t.Fatal("expected hostHasReadyAgent=true after re-enabling model")
	}

	// An available, enabled provider with an empty ModelCatalog (e.g., failed model/list probe)
	// still counts as ready, matching syncDefaultProviderForHost.
	emptyCatalogHost := client.Host{
		ID:        "local",
		Name:      "Local",
		ConnState: client.ConnConnected,
		Providers: []client.ProviderCapability{{
			Provider:     client.ProviderCodex,
			Available:    true,
			ModelCatalog: nil,
		}},
	}
	emptyPrefs := client.DefaultAgentPrefs()
	if !hostHasReadyAgent(emptyCatalogHost, emptyPrefs) {
		t.Fatal("expected hostHasReadyAgent=true when provider is available with empty ModelCatalog")
	}

	// If custom models are configured on an empty-catalog provider and all of them are disabled,
	// both hostHasReadyAgent and syncDefaultProviderForHost treat the provider as not ready.
	emptyPrefs.CustomModels[string(client.ProviderCodex)] = []string{"custom-gpt"}
	emptyPrefs.DisabledModels[client.ModelPrefKey(client.ProviderCodex, "custom-gpt")] = true
	if hostHasReadyAgent(emptyCatalogHost, emptyPrefs) {
		t.Fatal("expected hostHasReadyAgent=false when empty-catalog provider has all custom models disabled")
	}
	app := NewApp(client.NewMockClient(client.MockOptions{}), Options{})
	app.provider.Set(string(client.ProviderClaude))
	app.model.Set("claude-sonnet")
	app.agentPrefs.Set(emptyPrefs)
	app.syncDefaultProviderForHost(emptyCatalogHost)
	if got := app.provider.Peek(); got != string(client.ProviderClaude) {
		t.Fatalf("expected syncDefaultProviderForHost to skip provider with all custom models disabled, got %q", got)
	}
}
