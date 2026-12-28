package acp

import (
	"encoding/json"
	"strconv"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

type formOption struct{ Const, Title, Description string }
type formField struct {
	Type, Title, Description, Format string
	IsSecret                         bool
	OneOf                            []formOption
	Items                            struct{ AnyOf, OneOf []formOption }
}

func parseQuestions(raw json.RawMessage) []protocol.Question {
	var req struct {
		Mode, Message   string
		RequestedSchema struct{ Properties map[string]formField }
	}
	if json.Unmarshal(raw, &req) != nil || req.Mode != "form" {
		return nil
	}
	props := req.RequestedSchema.Properties
	var fields []protocol.Question
	for i := 0; len(props) > 0; i++ {
		id := "question_" + strconv.Itoa(i)
		f, ok := props[id]
		if !ok {
			return nil
		}
		delete(props, id)
		q := protocol.Question{ID: id, Header: f.Title, Text: f.Description, Multi: f.Type == "array", Secret: f.IsSecret || f.Format == "password"}
		if q.Text == "" {
			q.Text = req.Message
		}
		opts := f.OneOf
		if q.Multi {
			opts = f.Items.AnyOf
			if len(opts) == 0 {
				opts = f.Items.OneOf
			}
		} else if f.Type != "string" {
			return nil
		}
		if len(opts) == 0 {
			return nil
		}
		for _, o := range opts {
			q.Options = append(q.Options, protocol.QuestionOption{Label: o.Const, Description: o.Description})
		}
		if custom, ok := props[id+"_custom"]; ok {
			if custom.Type != "string" {
				return nil
			}
			q.Other = !custom.IsSecret && custom.Format != "password"
			delete(props, id+"_custom")
		}
		fields = append(fields, q)
	}
	return fields
}

func (s *session) elicit(id, raw json.RawMessage) {
	fields := parseQuestions(raw)
	if len(fields) == 0 {
		_ = s.rpc.Respond(id, map[string]string{"action": "decline"})
		return
	}
	s.emit(harness.Event{Kind: harness.EventQuestionRequested, Question: &harness.QuestionRequest{Questions: fields, Reply: func(q protocol.UserQuestion) error {
		if q.Status != "resolved" {
			return s.rpc.Respond(id, map[string]string{"action": "cancel"})
		}
		content := map[string]any{}
		for _, f := range fields {
			a := q.Answers[f.ID]
			if len(a.Picks) > 0 {
				if f.Multi {
					content[f.ID] = a.Picks
				} else {
					content[f.ID] = a.Picks[0]
				}
			}
			if a.Custom != "" {
				content[f.ID+"_custom"] = a.Custom
			}
		}
		if len(content) == 0 {
			return s.rpc.Respond(id, map[string]string{"action": "decline"})
		}
		return s.rpc.Respond(id, map[string]any{"action": "accept", "content": content})
	}}})
}
