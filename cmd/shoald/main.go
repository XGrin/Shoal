package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/XGrin/Shoal/internal/daemon"
	"github.com/XGrin/Shoal/internal/protocol"
)

func main() {
	var (
		dataDir         = flag.String("data-dir", daemon.DefaultDataDir(), "Engine data directory (holds SQLite DB, lock, discovery metadata)")
		listen          = flag.String("listen", "127.0.0.1:0", "Local loopback WebSocket RPC listen address")
		remoteListen    = flag.String("remote-listen", "", fmt.Sprintf("Optional explicit remote WSS listen address (e.g. 192.168.1.10:%[1]d or [::]:%[1]d); disabled by default", protocol.DefaultRemotePort))
		remoteAdvertise = flag.String("remote-advertise", "", "Optional client-reachable host[:port] offered as the preferred pairing address")
		tlsCert         = flag.String("tls-cert", "", "Optional PEM certificate path for -remote-listen (auto-generates self-signed ECDSA cert if omitted)")
		tlsKey          = flag.String("tls-key", "", "Optional PEM private key path for -remote-listen")
		tlsHosts        = flag.String("tls-hosts", "", "Optional comma-separated extra DNS/IP SANs for auto-generated TLS certificate")
		tokenFile       = flag.String("token-file", "", "Path to 0600 bearer token file (default <data-dir>/engine.token)")
		codexBin        = flag.String("codex-bin", "", "Optional explicit path to codex executable")
		acpBin          = flag.String("acp-bin", "", "Optional explicit path to claude-agent-acp executable")
		piBin           = flag.String("pi-bin", "", "Optional explicit path to pi executable")
	)
	flag.Parse()

	var hosts []string
	if strings.TrimSpace(*tlsHosts) != "" {
		for _, part := range strings.Split(*tlsHosts, ",") {
			if h := strings.TrimSpace(part); h != "" {
				hosts = append(hosts, h)
			}
		}
	}

	err := daemon.Run(context.Background(), daemon.Options{
		DataDir:         *dataDir,
		Listen:          *listen,
		RemoteListen:    *remoteListen,
		RemoteAdvertise: *remoteAdvertise,
		TLSCert:         *tlsCert,
		TLSKey:          *tlsKey,
		TLSHosts:        hosts,
		TokenFile:       *tokenFile,
		CodexBin:        *codexBin,
		ACPBin:          *acpBin,
		PiBin:           *piBin,
		PrintDiscovery:  true,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "shoald: %v\n", err)
		os.Exit(1)
	}
}
