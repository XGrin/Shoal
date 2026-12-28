package protocol

import (
	"errors"
	"slices"
	"strings"
)

const (
	FeatureUserQuestions             = "user_questions"
	MethodQuestionRespond            = "question.respond"
	ItemQuestion           ItemKind  = "question"
	EventQuestionRequested EventKind = "question.requested"
	EventQuestionResolved  EventKind = "question.resolved"
	EventQuestionExpired   EventKind = "question.expired"
)

type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type Question struct {
	ID      string           `json:"id"`
	Header  string           `json:"header"`
	Text    string           `json:"question"`
	Multi   bool             `json:"multiSelect"`
	Other   bool             `json:"isOther"`
	Secret  bool             `json:"isSecret,omitempty"`
	Options []QuestionOption `json:"options"`
}

type Answer struct {
	Picks  []string `json:"answers,omitempty"`
	Custom string   `json:"custom,omitempty"`
}

func (a Answer) Values() []string {
	if a.Custom != "" {
		return append(slices.Clone(a.Picks), a.Custom)
	}
	return a.Picks
}

type QuestionResponse struct {
	ID        string            `json:"question_id"`
	SessionID string            `json:"session_id"`
	RequestID string            `json:"request_id,omitempty"`
	Answers   map[string]Answer `json:"answers"`
}

type UserQuestion struct {
	QuestionResponse
	Questions []Question `json:"questions"`
	Status    string     `json:"status"`
}

var ErrQuestion = errors.New("invalid question or answer")

func (q UserQuestion) Validate() error {
	if len(q.Questions) == 0 || len(q.Questions) > 32 {
		return ErrQuestion
	}
	seen := map[string]bool{}
	for _, f := range q.Questions {
		if f.Secret || strings.TrimSpace(f.ID) == "" || seen[f.ID] || strings.TrimSpace(f.Text) == "" || len(f.Options) > 100 {
			return ErrQuestion
		}
		seen[f.ID] = true
		opts := map[string]bool{}
		for _, o := range f.Options {
			if strings.TrimSpace(o.Label) == "" || opts[o.Label] {
				return ErrQuestion
			}
			opts[o.Label] = true
		}
		a, ok := q.Answers[f.ID]
		if !ok {
			continue
		}
		n := len(a.Values())
		if n == 0 || !f.Multi && n > 1 || len(a.Custom) > 16384 || a.Custom != "" && (!f.Other && len(opts) > 0 || strings.TrimSpace(a.Custom) == "") {
			return ErrQuestion
		}
		for _, p := range a.Picks {
			if !opts[p] {
				return ErrQuestion
			}
			delete(opts, p)
		}
	}
	for k := range q.Answers {
		if !seen[k] {
			return ErrQuestion
		}
	}
	return nil
}
