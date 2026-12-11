package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/XGrin/Shoal/internal/transport"
)

type discoveryInfo struct {
	EngineID string `json:"engine_id"`
	URL      string `json:"url"`
	PID      int    `json:"pid"`
}

func defaultDataDir() string {
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "shoal")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".shoal")
	}
	return ".shoal"
}

func main() {
	var (
		dataDir   = flag.String("data-dir", defaultDataDir(), "Engine data directory containing engine.json and engine.token")
		wsURL     = flag.String("url", "", "Override Engine WebSocket URL")
		tokenFile = flag.String("token-file", "", "Override bearer token file path")
		timeout   = flag.Duration("timeout", 30*time.Second, "RPC request timeout")
	)
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: shoalctl [flags] <hello|stop|workspace|session|turn|approval|watch> ...")
		os.Exit(2)
	}

	url := *wsURL
	if url == "" {
		b, err := os.ReadFile(filepath.Join(*dataDir, "engine.json"))
		if err != nil {
			fmt.Fprintf(os.Stderr, "shoalctl: read engine.json: %v\n", err)
			os.Exit(1)
		}
		var info discoveryInfo
		if err := json.Unmarshal(b, &info); err != nil || info.URL == "" {
			fmt.Fprintf(os.Stderr, "shoalctl: invalid engine.json\n")
			os.Exit(1)
		}
		url = info.URL
	}

	tokPath := *tokenFile
	if tokPath == "" {
		tokPath = filepath.Join(*dataDir, "engine.token")
	}
	tokBytes, err := os.ReadFile(tokPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "shoalctl: read token file: %v\n", err)
		os.Exit(1)
	}
	token := strings.TrimSpace(string(tokBytes))

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	c, err := transport.Dial(ctx, url, token)
	if err != nil {
		fmt.Fprintf(os.Stderr, "shoalctl: connect: %v\n", err)
		os.Exit(1)
	}
	defer c.Close()

	printJSON := func(v any) {
		b, _ := json.MarshalIndent(v, "", "  ")
		fmt.Println(string(b))
	}
	fatal := func(err error) {
		fmt.Fprintf(os.Stderr, "shoalctl: %v\n", err)
		os.Exit(1)
	}

	switch args[0] {
	case "hello":
		res, err := c.Hello(ctx, protocol.HelloParams{ClientName: "shoalctl"})
		if err != nil {
			fatal(err)
		}
		printJSON(res)

	case "stop":
		if err := c.Shutdown(ctx); err != nil {
			fatal(err)
		}
		printJSON(map[string]bool{"stopped": true})

	case "workspace":
		if len(args) < 2 {
			fatal(fmt.Errorf("usage: shoalctl workspace <list|add> [path] [name]"))
		}
		switch args[1] {
		case "list":
			res, err := c.ListWorkspaces(ctx)
			if err != nil {
				fatal(err)
			}
			printJSON(res)
		case "add":
			if len(args) < 3 {
				fatal(fmt.Errorf("usage: shoalctl workspace add <root_path> [name]"))
			}
			name := ""
			if len(args) >= 4 {
				name = args[3]
			}
			res, err := c.AddWorkspace(ctx, protocol.WorkspaceAddParams{RootPath: args[2], Name: name})
			if err != nil {
				fatal(err)
			}
			printJSON(res)
		default:
			fatal(fmt.Errorf("unknown workspace subcommand %q", args[1]))
		}

	case "session":
		if len(args) < 2 {
			fatal(fmt.Errorf("usage: shoalctl session <list|create|get> ..."))
		}
		switch args[1] {
		case "list":
			wsID := ""
			if len(args) >= 3 {
				wsID = args[2]
			}
			res, err := c.ListSessions(ctx, protocol.SessionListParams{WorkspaceID: wsID})
			if err != nil {
				fatal(err)
			}
			printJSON(res)
		case "create":
			if len(args) < 4 {
				fatal(fmt.Errorf("usage: shoalctl session create <workspace_id> <codex|claude> [model]"))
			}
			model := ""
			if len(args) >= 5 {
				model = args[4]
			}
			res, err := c.CreateSession(ctx, protocol.SessionCreateParams{
				WorkspaceID: args[2],
				Provider:    protocol.Provider(args[3]),
				Model:       model,
			})
			if err != nil {
				fatal(err)
			}
			printJSON(res)
		case "get":
			if len(args) < 3 {
				fatal(fmt.Errorf("usage: shoalctl session get <session_id>"))
			}
			res, err := c.GetSession(ctx, protocol.SessionGetParams{SessionID: args[2]})
			if err != nil {
				fatal(err)
			}
			printJSON(res)
		default:
			fatal(fmt.Errorf("unknown session subcommand %q", args[1]))
		}

	case "turn":
		if len(args) < 3 {
			fatal(fmt.Errorf("usage: shoalctl turn <start|cancel> <session_id> [text]"))
		}
		switch args[1] {
		case "start":
			if len(args) < 4 {
				fatal(fmt.Errorf("usage: shoalctl turn start <session_id> <text>"))
			}
			res, err := c.StartTurn(ctx, protocol.TurnStartParams{
				SessionID: args[2],
				RequestID: fmt.Sprintf("ctl-%d", time.Now().UnixNano()),
				Input:     protocol.TurnInput{Text: strings.Join(args[3:], " ")},
			})
			if err != nil {
				fatal(err)
			}
			printJSON(res)
		case "cancel":
			res, err := c.CancelTurn(ctx, protocol.TurnCancelParams{SessionID: args[2]})
			if err != nil {
				fatal(err)
			}
			printJSON(res)
		default:
			fatal(fmt.Errorf("unknown turn subcommand %q", args[1]))
		}

	case "approval":
		if len(args) < 4 {
			fatal(fmt.Errorf("usage: shoalctl approval <approve|deny> <session_id> <approval_id>"))
		}
		approve := args[1] == "approve"
		if args[1] != "approve" && args[1] != "deny" {
			fatal(fmt.Errorf("expected approve or deny, got %q", args[1]))
		}
		res, err := c.RespondApproval(ctx, protocol.ApprovalRespondParams{
			SessionID:  args[2],
			ApprovalID: args[3],
			Approve:    approve,
		})
		if err != nil {
			fatal(err)
		}
		printJSON(res)

	case "watch":
		if len(args) < 2 {
			fatal(fmt.Errorf("usage: shoalctl watch <session_id> [after_seq]"))
		}
		var afterSeq int64
		if len(args) >= 3 {
			afterSeq, _ = strconv.ParseInt(args[2], 10, 64)
		}
		if _, err := c.Subscribe(ctx, args[1], afterSeq); err != nil {
			fatal(err)
		}
		for ev := range c.Events() {
			b, _ := json.Marshal(ev)
			fmt.Println(string(b))
		}

	default:
		fatal(fmt.Errorf("unknown command %q", args[0]))
	}
}
