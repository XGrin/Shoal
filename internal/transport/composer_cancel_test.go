package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

func TestClientConnBeginAtCompletionCancelsPrevious(t *testing.T) {
	connCtx, connCancel := context.WithCancel(context.Background())
	defer connCancel()
	cc := &clientConn{
		ctx:    connCtx,
		cancel: connCancel,
	}

	ctx1, finish1 := cc.beginAtCompletion()
	if ctx1.Err() != nil {
		t.Fatalf("first completion context already canceled: %v", ctx1.Err())
	}

	// Starting a second @ completion on the same connection must immediately cancel the first.
	ctx2, finish2 := cc.beginAtCompletion()
	select {
	case <-ctx1.Done():
	case <-time.After(time.Second):
		t.Fatal("first @ completion context was not canceled by second request")
	}
	if ctx2.Err() != nil {
		t.Fatalf("second completion context unexpectedly canceled: %v", ctx2.Err())
	}

	// Finishing the superseded first request must not clear or cancel the second request.
	finish1()
	if ctx2.Err() != nil {
		t.Fatalf("finish1 canceled active second request: %v", ctx2.Err())
	}

	// Starting a third request must still cancel ctx2 (proving finish1 did not wipe completeCancel).
	ctx3, finish3 := cc.beginAtCompletion()
	select {
	case <-ctx2.Done():
	case <-time.After(time.Second):
		t.Fatal("second @ completion context was not canceled by third request")
	}
	finish2()
	if ctx3.Err() != nil {
		t.Fatalf("third completion context unexpectedly canceled: %v", ctx3.Err())
	}
	finish3()

	// Concurrent stress check under -race: every superseded context must be canceled.
	const n = 32
	ctxs := make([]context.Context, n)
	finishes := make([]func(), n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ctx, finish := cc.beginAtCompletion()
			ctxs[idx] = ctx
			finishes[idx] = finish
		}(i)
	}
	wg.Wait()

	alive := 0
	for _, ctx := range ctxs {
		if ctx.Err() == nil {
			alive++
		}
	}
	if alive != 1 {
		t.Fatalf("expected exactly 1 active @ completion context, got %d", alive)
	}
	for _, finish := range finishes {
		finish()
	}
	for i, ctx := range ctxs {
		if ctx.Err() == nil {
			t.Fatalf("context %d still active after finish", i)
		}
	}
}

func TestAtCompletionSupersededErrorMapping(t *testing.T) {
	connCtx, connCancel := context.WithCancel(context.Background())
	defer connCancel()
	cc := &clientConn{
		ctx:    connCtx,
		cancel: connCancel,
		sendCh: make(chan []byte, 8),
	}

	readErrCode := func(t *testing.T) int {
		t.Helper()
		raw := <-cc.sendCh
		var msg protocol.RPCMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if msg.Error == nil {
			t.Fatalf("expected error response, got %+v", msg)
		}
		return msg.Error.Code
	}

	// Superseded @ completion context maps context.Canceled (direct or wrapped) to ErrCodeRequestSuperseded.
	ctx1, finish1 := cc.beginAtCompletion()
	ctx2, finish2 := cc.beginAtCompletion()
	defer finish1()
	defer finish2()

	for i, err := range []error{ctx1.Err(), context.Canceled, fmt.Errorf("wrapped: %w", context.Canceled)} {
		cc.sendAtCompletionError(json.RawMessage(fmt.Sprintf("%d", i+1)), ctx1, err)
		if code := readErrCode(t); code != protocol.ErrCodeRequestSuperseded {
			t.Fatalf("superseded case %d: code = %d, want %d", i, code, protocol.ErrCodeRequestSuperseded)
		}
	}

	// Active @ completion context receiving an unrelated context.Canceled does not claim superseded.
	cc.sendAtCompletionError(json.RawMessage("10"), ctx2, context.Canceled)
	if code := readErrCode(t); code != protocol.ErrCodeInternal {
		t.Fatalf("active @ completion with unrelated context.Canceled: code = %d, want %d", code, protocol.ErrCodeInternal)
	}

	// Generic sendMappedError leaves context.Canceled untouched (maps to ErrCodeInternal).
	cc.sendMappedError(json.RawMessage("11"), context.Canceled)
	if code := readErrCode(t); code != protocol.ErrCodeInternal {
		t.Fatalf("generic sendMappedError(context.Canceled): code = %d, want %d", code, protocol.ErrCodeInternal)
	}
}
