package harness

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

const (
	// MaxRPCLineBytes caps a single JSON-RPC NDJSON line from an agent subprocess.
	MaxRPCLineBytes = 8 * 1024 * 1024
)

// IncomingKind distinguishes server notifications, server-to-client requests, and transport EOF.
type IncomingKind int

const (
	IncomingNotification IncomingKind = iota
	IncomingRequest
	IncomingResponse
	IncomingEOF
)

// IncomingMsg represents one inbound message from an Agent stdio stream.
// IncomingResponse is delivered in exact stdout FIFO order after all preceding notifications.
type IncomingMsg struct {
	Kind      IncomingKind
	ID        json.RawMessage
	RequestID int64
	Method    string
	Params    json.RawMessage
	Result    json.RawMessage
	Err       error
}

type rpcOutcome struct {
	Result json.RawMessage
	Err    error
}

type rpcErrorObj struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// StdioRPC manages bidirectional NDJSON JSON-RPC 2.0 over a subprocess's stdin/stdout.
// Every pending outbound Request wakes immediately if stdout closes or stdin write fails.
type StdioRPC struct {
	stdin    io.WriteCloser
	writeMu  sync.Mutex
	nextID   atomic.Int64
	mu       sync.Mutex
	pending  map[int64]chan rpcOutcome
	barriers map[int64]struct{}
	closed   bool
	closeErr error
	incoming chan IncomingMsg
}

// NewStdioRPC starts a background reader goroutine over stdout and returns the client and incoming stream.
func NewStdioRPC(stdin io.WriteCloser, stdout io.Reader) (*StdioRPC, <-chan IncomingMsg) {
	c := &StdioRPC{
		stdin:    stdin,
		pending:  make(map[int64]chan rpcOutcome),
		barriers: make(map[int64]struct{}),
		incoming: make(chan IncomingMsg, 256),
	}
	go c.readLoop(stdout)
	return c, c.incoming
}

// SendBarrierRequest sends a JSON-RPC request whose response is delivered through the incoming
// stream as IncomingResponse in exact stdout FIFO order (preventing turn-end from racing ahead
// of buffered notifications, matching Zeron's ResponseBarrier pattern).
// ReserveID allocates a unique JSON-RPC request ID before sending.
func (c *StdioRPC) ReserveID() int64 {
	return c.nextID.Add(1)
}

func (c *StdioRPC) SendBarrierRequest(method string, params any) (int64, error) {
	id := c.ReserveID()
	return id, c.SendBarrierRequestWithID(id, method, params)
}

func (c *StdioRPC) SendBarrierRequestWithID(id int64, method string, params any) error {
	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		if err == nil {
			err = errors.New("agent process exited before responding")
		}
		c.mu.Unlock()
		return fmt.Errorf("%s: %w", method, err)
	}
	c.barriers[id] = struct{}{}
	c.mu.Unlock()

	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	if err := c.writeJSON(msg); err != nil {
		c.mu.Lock()
		delete(c.barriers, id)
		c.mu.Unlock()
		return fmt.Errorf("%s: write stdin: %w", method, err)
	}
	return nil
}

// Request sends a JSON-RPC request and blocks until the response arrives, ctx cancels, or transport closes.
func (c *StdioRPC) Request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan rpcOutcome, 1)

	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		if err == nil {
			err = errors.New("agent process exited before responding")
		}
		c.mu.Unlock()
		return nil, fmt.Errorf("%s: %w", method, err)
	}
	c.pending[id] = ch
	c.mu.Unlock()

	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	if err := c.writeJSON(msg); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, fmt.Errorf("%s: write stdin: %w", method, err)
	}

	select {
	case out := <-ch:
		if out.Err != nil {
			return nil, fmt.Errorf("%s: %w", method, out.Err)
		}
		return out.Result, nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, fmt.Errorf("%s: %w", method, ctx.Err())
	}
}

// Notify sends a JSON-RPC notification (no id, no response expected).
func (c *StdioRPC) Notify(method string, params any) error {
	msg := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	return c.writeJSON(msg)
}

// Respond sends a JSON-RPC result response to a server-to-client request.
func (c *StdioRPC) Respond(id json.RawMessage, result any) error {
	if result == nil {
		result = map[string]any{}
	}
	return c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	})
}

// RespondError sends a JSON-RPC error response to a server-to-client request.
func (c *StdioRPC) RespondError(id json.RawMessage, code int, message string) error {
	return c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	})
}

// CloseStdin closes the child process stdin pipe cleanly.
func (c *StdioRPC) CloseStdin() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.stdin == nil {
		return nil
	}
	return c.stdin.Close()
}

func (c *StdioRPC) writeJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.stdin.Write(data)
	return err
}

func (c *StdioRPC) failAllPending(err error) {
	c.mu.Lock()
	c.closed = true
	c.closeErr = err
	pending := c.pending
	c.pending = make(map[int64]chan rpcOutcome)
	c.mu.Unlock()

	for _, ch := range pending {
		select {
		case ch <- rpcOutcome{Err: err}:
		default:
		}
	}
}

func (c *StdioRPC) readLoop(stdout io.Reader) {
	defer close(c.incoming)
	reader := bufio.NewReaderSize(stdout, 64*1024)

	for {
		line, err := readBoundedLine(reader, MaxRPCLineBytes)
		if err != nil {
			eofErr := err
			if errors.Is(err, io.EOF) {
				eofErr = errors.New("agent process exited before responding")
			}
			c.failAllPending(eofErr)
			c.incoming <- IncomingMsg{Kind: IncomingEOF, Err: err}
			return
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}

		var env struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  *rpcErrorObj    `json:"error"`
		}
		if err := json.Unmarshal(trimmed, &env); err != nil {
			// Skip non-JSON chatter on stdout rather than tearing down the whole session.
			continue
		}

		hasID := len(bytes.TrimSpace(env.ID)) > 0 && !bytes.Equal(bytes.TrimSpace(env.ID), []byte("null"))
		if env.Method != "" {
			if hasID {
				c.incoming <- IncomingMsg{
					Kind:   IncomingRequest,
					ID:     append(json.RawMessage(nil), env.ID...),
					Method: env.Method,
					Params: env.Params,
				}
			} else {
				c.incoming <- IncomingMsg{
					Kind:   IncomingNotification,
					Method: env.Method,
					Params: env.Params,
				}
			}
			continue
		}

		if hasID {
			var reqID int64
			if err := json.Unmarshal(env.ID, &reqID); err == nil {
				c.mu.Lock()
				ch, ok := c.pending[reqID]
				delete(c.pending, reqID)
				_, isBarrier := c.barriers[reqID]
				delete(c.barriers, reqID)
				c.mu.Unlock()
				var rpcErr error
				if env.Error != nil {
					rpcErr = fmt.Errorf("%s (code %d)", env.Error.Message, env.Error.Code)
				}
				if ok {
					ch <- rpcOutcome{Result: env.Result, Err: rpcErr}
				}
				if isBarrier {
					c.incoming <- IncomingMsg{
						Kind:      IncomingResponse,
						RequestID: reqID,
						Result:    env.Result,
						Err:       rpcErr,
					}
				}
			}
		}
	}
}

func readBoundedLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		if err != nil {
			if len(buf) > 0 && errors.Is(err, io.EOF) {
				return buf, nil
			}
			return nil, err
		}
		if len(buf)+len(frag) > maxBytes {
			// Drain remainder of oversized line so reader stays aligned on newline boundary.
			for isPrefix {
				_, isPrefix, err = r.ReadLine()
				if err != nil {
					return nil, err
				}
			}
			return nil, nil
		}
		buf = append(buf, frag...)
		if !isPrefix {
			return buf, nil
		}
	}
}
