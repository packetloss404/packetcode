package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/redact"
)

type testQuestioner func(context.Context, string, Question) (Answer, error)

func (f testQuestioner) AskUser(ctx context.Context, jobID string, q Question) (Answer, error) {
	return f(ctx, jobID, q)
}

func TestAskUserValidationAndChoices(t *testing.T) {
	calls := 0
	tool := NewAskUserTool(testQuestioner(func(ctx context.Context, id string, q Question) (Answer, error) {
		calls++
		require.Equal(t, "job1", id)
		require.Equal(t, Question{Text: "Which tests?", Choices: []string{"Unit", "Integration"}}, q)
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(deadline), QuestionTimeout)
		return Answer{Choice: 2}, nil
	}), "job1", redact.New("fixture-you-must-hide"))
	require.False(t, tool.RequiresApproval())
	require.True(t, json.Valid(tool.Schema()))
	for _, raw := range []string{
		``, `{}`, `{"question":" "}`, `{"question":"foo"} null`,
		`{"question":"foo","job_id":"other"}`, `{"question":"foo","choices":["One"," one "]}`,
		`{"question":"foo","choices":[""]}`, `{"question":"foo","choices":["1","2","3","4","5","6","7","8","9"]}`,
		`{"question":"foo\u001b[2J"}`, `{"question":"foo\u202e"}`,
		`{"question":"foo","choices":["fixture-you-must-hide"]}`,
		`{"question":"` + strings.Repeat("x", 2049) + `"}`,
	} {
		got, err := tool.Execute(t.Context(), json.RawMessage(raw))
		require.NoError(t, err)
		require.True(t, got.IsError)
		require.NotContains(t, got.Content, "fixture-you-must-hide")
	}
	require.Zero(t, calls)
	got, err := tool.Execute(t.Context(), json.RawMessage(`{"question":"Which tests?","choices":["Unit","Integration"]}`))
	require.NoError(t, err)
	require.False(t, got.IsError)
	require.JSONEq(t, `{"answer":"Integration","choice":2}`, got.Content)
	require.Equal(t, 1, calls)
}

func TestAskUserDeadlineAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tool := NewAskUserTool(testQuestioner(func(ctx context.Context, _ string, _ Question) (Answer, error) {
			<-ctx.Done()
			return Answer{}, ctx.Err()
		}), "", nil)
		start := time.Now()
		raw := json.RawMessage(`{"question":"Continue?"}`)
		result, err := tool.Execute(t.Context(), raw)
		require.NoError(t, err)
		require.True(t, result.IsError)
		require.Contains(t, result.Content, "timed out")
		require.Equal(t, QuestionTimeout, time.Since(start))
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, cancel)
		_, err = tool.Execute(ctx, raw)
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, QuestionTimeout+time.Second, time.Since(start))
	})
}
