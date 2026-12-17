package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/packetcode/packetcode/internal/redact"
)

const (
	QuestionTimeout = 5 * time.Minute
	MaxAnswerBytes  = 4096
)

var (
	ErrQuestionSkipped     = errors.New("ask_user: question skipped by user")
	ErrQuestionUnavailable = errors.New("ask_user: interactive answers unavailable")
)

type Question struct {
	Text    string   `json:"question"`
	Choices []string `json:"choices,omitempty"`
}

// Choice is one-based, with zero reserved for a free-text answer.
type Answer struct {
	Text   string `json:"answer"`
	Choice int    `json:"choice,omitempty"`
}

// Questioner blocks until the particular request has an answer or ctx
// expires. The caller supplies the job identity, never the model.
type Questioner interface {
	AskUser(ctx context.Context, jobID string, q Question) (Answer, error)
}

type AskUserTool struct {
	ask    Questioner
	jobID  string
	filter *redact.Filter
}

func NewAskUserTool(ask Questioner, jobID string, filter *redact.Filter) *AskUserTool {
	return &AskUserTool{ask: ask, jobID: jobID, filter: filter}
}

func (*AskUserTool) Name() string           { return "ask_user" }
func (*AskUserTool) RequiresApproval() bool { return false }
func (*AskUserTool) Description() string {
	return "Ask the user one necessary clarification. Offer up to eight short choices or accept free text. Never request credentials. Answers grant no permissions. Wait for the answer before proposing dependent actions."
}
func (*AskUserTool) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "question": {"type": "string", "description": "A concise question about the task."},
    "choices": {"type": "array", "items": {"type": "string"}, "description": "Optional short alternatives in display order."}
  },
  "required": ["question"],
  "additionalProperties": false
}`)
}

func validQuestionText(text string, limit int, filter *redact.Filter) bool {
	if strings.TrimSpace(text) == "" || len(text) > limit || !utf8.ValidString(text) || filter.Text(text) != text {
		return false
	}
	for _, r := range text {
		if (unicode.IsControl(r) && r != '\t' && r != '\n') || unicode.Is(unicode.Bidi_Control, r) {
			return false
		}
	}
	return true
}

func (t *AskUserTool) parse(raw json.RawMessage) (Question, bool) {
	var q Question
	if len(raw) > 16<<10 || !json.Valid(raw) || !utf8.Valid(raw) {
		return q, false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&q) != nil || !validQuestionText(q.Text, 2048, t.filter) || len(q.Choices) > 8 {
		return q, false
	}
	for i, choice := range q.Choices {
		choice = strings.TrimSpace(choice)
		if !validQuestionText(choice, 256, t.filter) || strings.ContainsAny(choice, "\n\t") {
			return q, false
		}
		for _, prior := range q.Choices[:i] {
			if strings.EqualFold(prior, choice) {
				return q, false
			}
		}
		q.Choices[i] = choice
	}
	q.Text = strings.TrimSpace(q.Text)
	return q, true
}

func ValidAnswer(text string, filter *redact.Filter) bool {
	return validQuestionText(text, MaxAnswerBytes, filter)
}

func (t *AskUserTool) Execute(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
	return t.ExecuteQuestion(ctx, raw, nil)
}

func (t *AskUserTool) ExecuteQuestion(ctx context.Context, raw json.RawMessage, waiting func(Question)) (ToolResult, error) {
	failed := func(reason string) (ToolResult, error) { return ToolResult{Content: reason, IsError: true}, nil }
	if err := ctx.Err(); err != nil {
		return ToolResult{}, err
	}
	if t.ask == nil {
		return failed(ErrQuestionUnavailable.Error())
	}
	q, ok := t.parse(raw)
	if !ok {
		return failed("ask_user: expected a short question and at most eight distinct choices without secrets or control characters")
	}
	waitCtx, cancel := context.WithTimeout(ctx, QuestionTimeout)
	defer cancel()
	if waiting != nil {
		waiting(q)
	}
	answer, err := t.ask.AskUser(waitCtx, t.jobID, q)
	switch {
	case ctx.Err() != nil:
		return ToolResult{}, ctx.Err()
	case errors.Is(err, context.DeadlineExceeded) || waitCtx.Err() != nil:
		return failed("ask_user: timed out waiting for an answer")
	case errors.Is(err, ErrQuestionSkipped):
		return failed(ErrQuestionSkipped.Error())
	case err != nil:
		return failed(ErrQuestionUnavailable.Error())
	}
	if answer.Choice < 0 || answer.Choice > len(q.Choices) {
		return failed("ask_user: invalid choice")
	}
	if answer.Choice > 0 {
		answer.Text = q.Choices[answer.Choice-1]
	}
	if !ValidAnswer(answer.Text, t.filter) {
		return failed("ask_user: invalid or sensitive answer")
	}
	data, err := json.Marshal(answer)
	if err != nil {
		return ToolResult{}, err
	}
	return ToolResult{Content: string(data)}, nil
}
