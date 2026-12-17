package harness

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

// ModelCatalogCache belongs to one adapter. Probes run outside the lock so
// changing the executable never waits for the outgoing subprocess.
type ModelCatalogCache struct {
	mu      sync.Mutex
	probing chan struct{}
	bin     string
	modTime time.Time
	expires time.Time
	catalog protocol.ModelCatalog
}

func (c *ModelCatalogCache) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.probing = nil
	c.catalog = nil
	c.expires = time.Time{}
}

func (c *ModelCatalogCache) Load(bin string, probe func(context.Context, string) ([]protocol.ModelInfo, error)) protocol.ModelCatalog {
	for retried := false; ; {
		var modTime time.Time
		if st, err := os.Stat(bin); err == nil {
			modTime = st.ModTime()
		}
		c.mu.Lock()
		if c.bin == bin && c.modTime.Equal(modTime) && time.Now().Before(c.expires) {
			out := c.catalog.Clone()
			c.mu.Unlock()
			return out
		}
		if done := c.probing; done != nil {
			c.mu.Unlock()
			<-done
			continue
		}
		done := make(chan struct{})
		c.probing = done
		c.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		models, err := probe(ctx, bin)
		cancel()

		c.mu.Lock()
		// An invalidation during discovery supersedes this probe.
		if c.probing != done {
			close(done)
			c.mu.Unlock()
			if !retried {
				retried = true
				continue
			}
			return nil
		}
		c.probing = nil
		ttl := time.Minute
		if err != nil || len(models) == 0 {
			ttl = 15 * time.Second
			models = nil
			if c.bin == bin && c.modTime.Equal(modTime) {
				models = c.catalog
			}
		}
		c.bin, c.modTime, c.expires = bin, modTime, time.Now().Add(ttl)
		c.catalog = models
		out := c.catalog.Clone()
		close(done)
		c.mu.Unlock()
		return out
	}
}
