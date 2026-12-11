package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/XGrin/Shoal/internal/daemon"
)

func main() {
	var (
		dataDir   = flag.String("data-dir", daemon.DefaultDataDir(), "Engine data directory (holds SQLite DB, lock, discovery metadata)")
		listen    = flag.String("listen", "127.0.0.1:0", "WebSocket RPC listen address (default loopback ephemeral port)")
		tokenFile = flag.String("token-file", "", "Path to 0600 bearer token file (default <data-dir>/engine.token)")
		codexBin  = flag.String("codex-bin", "", "Optional explicit path to codex executable")
		acpBin    = flag.String("acp-bin", "", "Optional explicit path to claude-agent-acp executable")
	)
	flag.Parse()

	err := daemon.Run(context.Background(), daemon.Options{
		DataDir:        *dataDir,
		Listen:         *listen,
		TokenFile:      *tokenFile,
		CodexBin:       *codexBin,
		ACPBin:         *acpBin,
		PrintDiscovery: true,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "shoald: %v\n", err)
		os.Exit(1)
	}
}
