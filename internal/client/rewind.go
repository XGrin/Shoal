package client

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/XGrin/Shoal/internal/protocol"
)

type Rewinder interface {
	Rewind(context.Context, SessionKey, protocol.RewindRequest) (protocol.Rewind, error)
}

func (c *EngineClient) Rewind(ctx context.Context, key SessionKey, p protocol.RewindRequest) (out protocol.Rewind, err error) {
	rpc, err := c.connectedRPC(key.HostID)
	if err != nil {
		return out, err
	}
	c.mu.Lock()
	hc := c.hosts[key.HostID]
	supported := hc != nil && hc.rpc == rpc && slices.Contains(hc.host.Features, protocol.FeatureRewind)
	c.mu.Unlock()
	if !supported {
		return out, errors.New("Engine does not support session.rewind")
	}
	p.SessionID = key.SessionID
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	err = rpc.Call(ctx, protocol.FeatureRewind, p, &out)
	return out, mapRPCError(err)
}

func (m *MockClient) Rewind(_ context.Context, key SessionKey, p protocol.RewindRequest) (out protocol.Rewind, err error) {
	m.mu.Lock()
	defer func() {
		m.mu.Unlock()
		if err == nil && p.Action != "preview" {
			m.emit(Event{Kind: EventSessionReloaded, HostID: key.HostID, SessionID: key.SessionID})
		}
	}()
	ss := m.sessions[key]
	if ss == nil {
		return out, ErrSessionNotFound
	}
	if p.Action == "restore" && ss.Rewind != nil && ss.Rewind.Token == p.Token {
		out = *ss.Rewind
		ss.Rewind = nil
		m.items[key] = append(m.items[key], m.hidden[key]...)
		delete(m.hidden, key)
		return out, nil
	}
	items := m.items[key]
	start := slices.IndexFunc(items, func(it *Item) bool { return it.TurnID == p.TurnID && it.Kind == ItemUserMessage })
	if start < 0 || ss.Rewind != nil {
		return out, ErrSessionNotFound
	}
	it := items[start]
	out = protocol.Rewind{TurnID: p.TurnID, Token: it.ID, Running: ss.ActiveTurnID != "", Message: protocol.MessagePayload{Text: it.Markdown, Attachments: it.Attachments}}
	for _, i := range items[start:] {
		if i.Kind == ItemUserMessage {
			out.Count++
		}
	}
	for _, i := range items[start:] {
		if i.Tool == nil || i.Tool.Name != "Edit" || i.Tool.Undone {
			continue
		}
		file := protocol.UndoFile{Path: strings.TrimPrefix(i.Tool.FilePath, ss.CWD+"/"), Action: "modify"}
		if out.Running {
			file.Conflict = "busy"
		} else if key.SessionID == "sess-git-conflict" {
			file.Conflict = "changed"
		}
		out.Files = append(out.Files, file)
	}
	if p.Action == "preview" {
		return out, nil
	}
	if p.Action != "apply" || p.Token != out.Token {
		return out, ErrSessionNotFound
	}
	if cancel := m.activeCancel[key]; cancel != nil {
		cancel()
		delete(m.activeCancel, key)
	}
	ss.ActiveTurnID = ""
	ss.State = SessionIdle
	out.Reverted = p.Files
	ss.Rewind = &out
	m.hidden[key] = items[start:]
	m.items[key] = items[:start:start]
	return out, nil
}
