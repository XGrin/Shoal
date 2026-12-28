package client

import (
	"context"
	"fmt"
	"slices"

	"github.com/XGrin/Shoal/internal/protocol"
)

type QuestionResponder interface {
	RespondQuestion(context.Context, SessionKey, protocol.QuestionResponse) error
}

func (c *EngineClient) RespondQuestion(ctx context.Context, key SessionKey, p protocol.QuestionResponse) error {
	rpc, err := c.connectedRPC(key.HostID)
	if err != nil {
		return err
	}
	c.mu.Lock()
	h := c.hosts[key.HostID]
	ok := h != nil && h.rpc == rpc && slices.Contains(h.host.Features, protocol.FeatureUserQuestions)
	c.mu.Unlock()
	if !ok {
		return fmt.Errorf("questions unavailable")
	}
	p.SessionID = key.SessionID
	ctx, cancel := withDefaultTimeout(ctx, c.opts.RPCTimeout)
	defer cancel()
	var q protocol.UserQuestion
	if err := rpc.Call(ctx, protocol.MethodQuestionRespond, p, &q); err != nil {
		return mapRPCError(err)
	}
	if q.ID != p.ID || q.Status != "resolved" {
		return protocol.ErrQuestion
	}
	return nil
}

// startMockQuestion takes ownership of the lock held by SendMessage.
func (m *MockClient) startMockQuestion(key SessionKey, s *Session, user *Item) error {
	id := "q-" + user.ID
	q := protocol.UserQuestion{QuestionResponse: protocol.QuestionResponse{ID: id, SessionID: key.SessionID}, Status: "pending", Questions: []protocol.Question{
		{ID: "stack", Header: "技术栈", Text: "你希望使用哪种前端框架？", Other: true, Options: []protocol.QuestionOption{{Label: "React", Description: "组件生态丰富，适合复杂交互"}, {Label: "Vue", Description: "模板简洁，适合快速迭代"}, {Label: "Svelte", Description: "编译时优化，运行时开销小"}}},
		{ID: "targets", Header: "部署平台", Text: "需要支持哪些平台？", Multi: true, Options: []protocol.QuestionOption{{Label: "Web"}, {Label: "iOS"}, {Label: "Android"}}},
		{ID: "name", Header: "项目名称", Text: "项目叫什么名字？", Other: true},
	}}
	it := &Item{ID: id, Kind: ItemQuestion, SessionID: key.SessionID, TurnID: user.TurnID, CreatedAt: user.CreatedAt, Question: &q}
	m.items[key] = append(m.items[key], user, it)
	s.State = SessionWaitingApproval
	sc := *s
	m.mu.Unlock()
	for _, v := range []*Item{user, it} {
		m.emit(Event{Kind: EventItemAdded, HostID: key.HostID, SessionID: key.SessionID, ItemID: v.ID, Item: v})
	}
	m.emit(Event{Kind: EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &sc})
	return nil
}

func (m *MockClient) RespondQuestion(_ context.Context, key SessionKey, p protocol.QuestionResponse) error {
	return m.finishQuestion(key, p, "resolved")
}

func (m *MockClient) finishQuestion(key SessionKey, p protocol.QuestionResponse, status string) error {
	m.mu.Lock()
	for _, it := range m.items[key] {
		if it.ID != p.ID || it.Question == nil || it.Question.Status != "pending" {
			continue
		}
		q := *it.Question
		q.Answers = p.Answers
		q.Status = status
		if err := q.Validate(); err != nil {
			m.mu.Unlock()
			return err
		}
		it.Question = &q
		cp := cloneItem(it)
		s := m.sessions[key]
		s.State = m.idleOrWaitingStateLocked(key)
		s.ActiveTurnID = ""
		delete(m.activeTurnStarted, key)
		sc := *s
		m.mu.Unlock()
		m.emit(Event{Kind: EventItemCompleted, HostID: key.HostID, SessionID: key.SessionID, ItemID: p.ID, Item: &cp})
		m.emit(Event{Kind: EventSessionUpdated, HostID: key.HostID, SessionID: key.SessionID, Session: &sc})
		return nil
	}
	m.mu.Unlock()
	return protocol.ErrQuestion
}
