package engine

import (
	"log/slog"
	"time"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
	"github.com/google/uuid"
)

type liveQuestion struct {
	session, turn string
	request       *harness.QuestionRequest
	timer         *time.Timer
}

func (e *Engine) askQuestion(session, turn string, r *harness.QuestionRequest) {
	if r == nil {
		return
	}
	var fields []protocol.Question
	for _, f := range r.Questions {
		if !f.Secret {
			fields = append(fields, f)
		}
	}
	e.questionMu.Lock()
	e.liveMu.Lock()
	cancelled := e.cancelPending[turn]
	e.liveMu.Unlock()
	if turn != "" && !cancelled && e.baseCtx.Err() == nil && len(fields) > 0 {
		id := "q-" + uuid.NewString()
		ev, err := e.store.Ask(session, turn, id, fields)
		if err == nil {
			if e.questions == nil {
				e.questions = make(map[string]liveQuestion)
			}
			timeout := e.approvalTimeout
			if r.Timeout > 0 && r.Timeout < timeout {
				timeout = r.Timeout
			}
			timer := time.AfterFunc(timeout, func() { e.endQuestion(session, id, "expired") })
			e.questions[id] = liveQuestion{session, turn, r, timer}
			e.questionMu.Unlock()
			e.publishQuestion(ev)
			return
		}
		slog.Warn("question rejected", "error", err)
	}
	e.questionMu.Unlock()
	if err := r.Reply(protocol.UserQuestion{Status: "cancelled"}); err != nil {
		slog.Warn("cancel question", "error", err)
	}
}

func (e *Engine) RespondQuestion(client string, p protocol.QuestionResponse) (protocol.UserQuestion, error) {
	return e.resolveQuestion(client, p, "resolved")
}

func (e *Engine) resolveQuestion(client string, p protocol.QuestionResponse, status string) (protocol.UserQuestion, error) {
	e.questionMu.Lock()
	q, ev, err := e.store.Answer(client, p, status)
	live, ok := e.questions[p.ID]
	// A replay has no new event and must never send a second provider reply.
	deliver := ok && live.session == p.SessionID && (err == nil && ev.Seq != 0 || status != "resolved")
	if deliver {
		delete(e.questions, p.ID)
		live.timer.Stop()
	}
	e.questionMu.Unlock()
	if err == nil && ev.Seq != 0 {
		e.publishQuestion(ev)
	}
	if deliver {
		if err != nil {
			q = protocol.UserQuestion{Status: "cancelled"}
		}
		if sendErr := live.request.Reply(q); sendErr != nil {
			slog.Warn("deliver question response", "error", sendErr)
			return q, sendErr
		}
	}
	return q, err
}

func (e *Engine) endQuestion(session, id, status string) {
	if _, err := e.resolveQuestion("", protocol.QuestionResponse{SessionID: session, ID: id}, status); err != nil {
		slog.Debug("end question", "error", err)
	}
}

// A provider-side resolution needs no reply, even when another client handled it.
func (e *Engine) withdrawQuestion(session, turn, correlation string) {
	e.questionMu.Lock()
	var target string
	for id, q := range e.questions {
		if q.session == session && q.turn == turn && q.request.CorrelationID == correlation {
			target = id
			break
		}
	}
	if target == "" {
		e.questionMu.Unlock()
		return
	}
	_, ev, err := e.store.Answer("", protocol.QuestionResponse{ID: target, SessionID: session}, "expired")
	if err == nil {
		e.questions[target].timer.Stop()
		delete(e.questions, target)
	}
	e.questionMu.Unlock()
	if err != nil {
		slog.Warn("withdraw question", "error", err)
		return
	}
	e.publishQuestion(ev)
}

func (e *Engine) cancelQuestions(turn string) {
	e.questionMu.Lock()
	pending := map[string]string{}
	for id, q := range e.questions {
		if turn == "" || turn == q.turn {
			pending[id] = q.session
		}
	}
	e.questionMu.Unlock()
	for id, session := range pending {
		e.endQuestion(session, id, "cancelled")
	}
}

func (e *Engine) publishQuestion(ev protocol.SessionEvent) {
	e.publish(ev)
	e.publishSubagentApproval(ev.TurnID)
}
