package transport

import (
	"context"

	"github.com/XGrin/Shoal/internal/rpcclient"
)

// RPCClient re-exports rpcclient.Client for callers already importing internal/transport.
type RPCClient = rpcclient.Client

// Dial connects to a shoald WebSocket endpoint using Authorization: Bearer <token>.
func Dial(ctx context.Context, wsURL, token string) (*RPCClient, error) {
	return rpcclient.Dial(ctx, wsURL, token)
}
