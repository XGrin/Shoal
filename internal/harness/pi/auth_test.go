package pi

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestPiAuthStateFromModelCatalogProbe(t *testing.T) {
	dir := t.TempDir()
	fakeBin := filepath.Join(dir, "pi-stub")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write stub: %v", err)
	}

	ad := NewAdapter(Config{Binary: fakeBin})

	// 1. Static capabilities must stay unknown and provide login command + recommended version.
	st := ad.StaticCapabilities()
	if st.AuthState != protocol.AuthUnknown || st.LoginCommand != "pi /login" || st.RecommendedVersion == "" {
		t.Fatalf("unexpected static caps: %+v", st)
	}

	// 2. Successful probe with 0 available models -> AuthUnconfigured.
	catalog, ok := ad.catalog.LoadWithStatus(fakeBin, func(context.Context, string) ([]protocol.ModelInfo, error) {
		return nil, nil
	})
	if !ok || len(catalog) != 0 {
		t.Fatalf("expected ok=true empty catalog, got ok=%v len=%d", ok, len(catalog))
	}

	// 3. Invalidate and return non-empty models -> ok=true non-empty.
	ad.InvalidateCache()
	catalog, ok = ad.catalog.LoadWithStatus(fakeBin, func(context.Context, string) ([]protocol.ModelInfo, error) {
		return []protocol.ModelInfo{{ID: "openai/gpt-5.4", DisplayName: "GPT-5.4"}}, nil
	})
	if !ok || len(catalog) != 1 {
		t.Fatalf("expected ok=true 1 model, got ok=%v len=%d", ok, len(catalog))
	}

	// 4. Failed probe after invalidation -> ok=false (degrades to AuthUnknown, never false-positives).
	ad.InvalidateCache()
	catalog, ok = ad.catalog.LoadWithStatus(fakeBin, func(context.Context, string) ([]protocol.ModelInfo, error) {
		return nil, context.DeadlineExceeded
	})
	if ok || len(catalog) != 0 {
		t.Fatalf("expected ok=false on timeout, got ok=%v len=%d", ok, len(catalog))
	}

	// 5. Live auth override delegates to harness.AuthStatusCache and clears on ClearExpiredAuth / InvalidateCache.
	ad.UpdateAuthState(protocol.AuthExpired, "")
	if ov, ok := ad.auth.Override(); !ok || ov.State != protocol.AuthExpired {
		t.Fatalf("expected AuthExpired override, got %+v ok=%v", ov, ok)
	}
	ad.ClearExpiredAuth()
	if _, ok := ad.auth.Override(); ok {
		t.Fatal("expected ClearExpiredAuth to clear expired override")
	}
	ad.UpdateAuthState(protocol.AuthUnauthenticated, "")
	ad.InvalidateCache()
	if _, ok := ad.auth.Override(); ok {
		t.Fatal("expected InvalidateCache to clear auth override")
	}
}
