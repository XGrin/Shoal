package acp

import (
	"encoding/json"
	"io"
	"testing"

	"github.com/XGrin/Shoal/internal/harness"
	"github.com/XGrin/Shoal/internal/protocol"
)

func TestQuestionForm(t *testing.T) {
	var out permissionWriter
	reader, writer := io.Pipe()
	defer writer.Close()
	rpc, _ := harness.NewStdioRPC(&out, reader)
	s := &session{rpc: rpc, events: make(chan harness.Event, 1)}
	s.handleServerRequest(json.RawMessage("1"), "session/create_elicitation", json.RawMessage(`{"mode":"form","requestedSchema":{"properties":{"question_1":{"type":"array","description":"Platforms","items":{"anyOf":[{"const":"Mac"}]}},"question_0":{"type":"string","description":"Framework","oneOf":[{"const":"Vue"}]},"question_0_custom":{"type":"string","_meta":{"_askUserQuestionCustomAnswer":{"questionId":"question_0"}}}}}}`))
	if len(s.events) != 1 {
		t.Fatal(out.String())
	}
	req := (<-s.events).Question
	if !req.Questions[0].Other || !req.Questions[1].Multi {
		t.Fatal(req)
	}
	if err := req.Reply(protocol.UserQuestion{Status: "resolved", QuestionResponse: protocol.QuestionResponse{Answers: map[string]protocol.Answer{"question_0": {Custom: "custom"}, "question_1": {Picks: []string{"Mac"}}}}}); err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Result struct {
			Action  string
			Content struct {
				Custom string   `json:"question_0_custom"`
				Picks  []string `json:"question_1"`
			}
		}
	}
	if json.Unmarshal(out.Bytes(), &resp) != nil || resp.Result.Action != "accept" || resp.Result.Content.Custom != "custom" || len(resp.Result.Content.Picks) != 1 {
		t.Fatal(out.String())
	}
	if parseQuestions(json.RawMessage(`{"mode":"form","requestedSchema":{"properties":{"password":{"type":"string"}}}}`)) != nil {
		t.Fatal("generic form accepted")
	}
}
