package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestModelCatalogCache(t *testing.T) {
	var cache ModelCatalogCache
	var calls atomic.Int32
	probe := func(ctx context.Context, bin string) ([]protocol.ModelInfo, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("probe without deadline")
		}
		if calls.Add(1) > 1 {
			return nil, errors.New("probe failed")
		}
		return []protocol.ModelInfo{{ID: bin, SupportedReasoningEffort: []string{"high"}}}, nil
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			got := cache.Load("one", probe)
			if len(got) != 1 || got[0].SupportedReasoningEffort[0] != "high" {
				t.Error(got)
				return
			}
			got[0].SupportedReasoningEffort[0] = "low"
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	cache.expires = time.Now().Add(-time.Second)
	for range 2 {
		if got := cache.Load("one", probe); len(got) != 1 || got[0].ID != "one" || got[0].SupportedReasoningEffort[0] != "high" {
			t.Fatal(got)
		}
	}
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
	if got := cache.Load("two", probe); len(got) != 0 || calls.Load() != 3 {
		t.Fatal(got)
	}
}

func TestInvalidateDuringModelProbe(t *testing.T) {
	var cache ModelCatalogCache
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	var firstResult protocol.ModelCatalog
	go func() {
		defer close(done)
		firstResult = cache.Load("one", func(context.Context, string) ([]protocol.ModelInfo, error) {
			if calls.Add(1) == 1 {
				close(started)
				<-release
				return []protocol.ModelInfo{{ID: "stale"}}, nil
			}
			return []protocol.ModelInfo{{ID: "fresh"}}, nil
		})
	}()
	<-started
	cache.Invalidate()
	close(release)
	<-done
	if len(firstResult) != 1 || firstResult[0].ID != "fresh" {
		t.Fatalf("expected invalidated probe caller to retry and get fresh catalog, got %v", firstResult)
	}
	got := cache.Load("one", func(context.Context, string) ([]protocol.ModelInfo, error) {
		t.Fatal("expected cached fresh catalog without re-probing")
		return nil, nil
	})
	if len(got) != 1 || got[0].ID != "fresh" {
		t.Fatal(got)
	}
}

func TestModelCatalogDoesNotCarryStaleCatalogAcrossBinaryModTimeChange(t *testing.T) {
	var cache ModelCatalogCache
	bin := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(bin, []byte("v1"), 0o700); err != nil {
		t.Fatal(err)
	}
	got := cache.Load(bin, func(context.Context, string) ([]protocol.ModelInfo, error) {
		return []protocol.ModelInfo{{ID: "v1-model"}}, nil
	})
	if len(got) != 1 || got[0].ID != "v1-model" {
		t.Fatalf("unexpected v1 catalog: %v", got)
	}
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(bin, later, later); err != nil {
		t.Fatal(err)
	}
	got2 := cache.Load(bin, func(context.Context, string) ([]protocol.ModelInfo, error) {
		return nil, errors.New("probe failed after upgrade")
	})
	if len(got2) != 0 {
		t.Fatalf("expected empty catalog after binary modTime change + failed probe, got %v", got2)
	}
}
