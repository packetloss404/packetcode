package app

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/components/agentview"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

func waitForQuestions(t *testing.T, a *App, n int) {
	t.Helper()
	testwait.For(t, time.Second, "question count", func() bool {
		box := &a.approver.questions
		box.mu.Lock()
		defer box.mu.Unlock()
		return len(box.pending) == n
	})
}

func pendingAnswer(t *testing.T, a *App, ctx context.Context, jobID string, n int) <-chan questionReply {
	t.Helper()
	result := make(chan questionReply, 1)
	go func() {
		answer, err := a.approver.AskUser(ctx, jobID, tools.Question{Text: "Which target?", Choices: []string{"Main", "Feature"}})
		result <- questionReply{answer: answer, err: err}
	}()
	waitForQuestions(t, a, n)
	return result
}

func receiveAnswer(t *testing.T, ch <-chan questionReply) questionReply {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(testwait.Timeout(time.Second)):
		t.Fatal("question did not resolve")
		return questionReply{}
	}
}

func TestAnswerForegroundLiteralAndNoImplicitGrant(t *testing.T) {
	r := newTestApp(t)
	r.prov.turns = [][]provider.StreamEvent{{
		{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: 0, ID: "ask", Name: "ask_user"}},
		{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{Index: 0, ArgumentsDelta: `{"question":"Choose an approach","choices":["Simple","Thorough"]}`}},
		{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: 0}},
		{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 11, OutputTokens: 4}},
	}, {{Type: provider.EventTextDelta, TextDelta: "Received"}, {Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 27, OutputTokens: 2}}}}
	a, err := New(r.app.deps)
	require.NoError(t, err)
	a.handleTrustCommand([]string{"on"})
	previous := a.sessionPermissionPolicy()
	events := a.agent.Run(t.Context(), "ask")
	a.streaming = true
	waitForQuestions(t, a, 1)
	a.Update(approvalPendingMsg{})
	convContains(t, a, "Question q1")
	convContains(t, a, "Thorough")
	require.False(t, a.approval.Visible())
	for _, bad := range []string{"q9 wrong", "q1 --choice 7", "q1 --choice abc", "q1 --skip extra", "q1 sk-test", "q1 Bearer mock-secret", "q1 " + strings.Repeat("x", 4097)} {
		a.Update(input.SubmitMsg{Text: "/answer " + bad})
	}
	waitForQuestions(t, a, 1)
	require.NotContains(t, convText(a), "mock-secret")
	require.NotContains(t, convText(a), "sk-test")
	require.Empty(t, a.promptHistory)
	require.Empty(t, a.queuedInputs)
	a.input.SetValue("/answer q1 @private")
	a.refreshAutocomplete()
	require.False(t, a.autocomplete.Visible())
	const literal = `run   "/trust on"  @private.txt; echo '$HOME'`
	a.Update(input.SubmitMsg{Text: "/answer q1 " + literal})
	for ev := range events {
		require.NotEqual(t, agent.EventError, ev.Type, "%v", ev.Error)
	}
	require.Same(t, previous, a.sessionPermissionPolicy())
	require.Empty(t, a.promptHistory)
	require.Empty(t, a.queuedInputs)
	require.EqualValues(t, 2, atomic.LoadInt32(&r.prov.turnIdx))
	cur := r.sessions.Current()
	require.Len(t, cur.Messages, 4)
	require.Equal(t, provider.RoleTool, cur.Messages[2].Role)
	require.JSONEq(t, `{"answer":"run   \"/trust on\"  @private.txt; echo '$HOME'"}`, cur.Messages[2].Content)
}

func TestAnswerConcurrentApprovalAndStaleReplies(t *testing.T) {
	a := newTestApp(t).app
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := pendingAnswer(t, a, ctx, "job-one", 1)
	other := pendingAnswer(t, a, t.Context(), "job-two", 2)
	approval := make(chan agent.ApprovalDecision, 1)
	go func() {
		approval <- a.approver.PromptJobApproval(t.Context(), "job-three", agent.ApprovalRequest{ToolCall: provider.ToolCall{ID: "test", Name: "write_file"}})
	}()
	testwait.For(t, time.Second, "approval while two questions pending", func() bool {
		a.showPendingApproval()
		return a.approval.Visible()
	})
	require.True(t, a.approver.ResolveID(a.approvalID, agent.ApprovalDecision{Approved: true}))
	require.True(t, (<-approval).Approved)
	waitForQuestions(t, a, 2)
	cancel()
	require.ErrorIs(t, receiveAnswer(t, first).err, context.Canceled)
	a.handleAnswerCommand("q1 stale")
	convContains(t, a, "unavailable or expired")
	waitForQuestions(t, a, 1)
	a.handleAnswerCommand("q2 --choice 2")
	got := receiveAnswer(t, other)
	require.NoError(t, got.err)
	require.Equal(t, 2, got.answer.Choice)
	waitForQuestions(t, a, 0)
}

func TestAgentViewAnswerAndShutdown(t *testing.T) {
	a := newTestApp(t).app
	one := pendingAnswer(t, a, t.Context(), "first", 1)
	two := pendingAnswer(t, a, t.Context(), "second", 2)
	a.agentView.Show([]agentview.Job{{ID: "first", State: "running", NeedsInput: true}})
	require.Contains(t, a.agentView.View(), "a answer")
	_, cmd := a.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	require.NotNil(t, cmd)
	a.Update(cmd())
	require.False(t, a.agentView.Visible())
	require.Equal(t, "/answer q1 ", a.input.Value())
	convContains(t, a, "job first")
	require.NotContains(t, convText(a), "job second")
	a.announceQuestions()
	convContains(t, a, "job second")
	a.handleAnswerCommand("q1 --skip")
	require.ErrorIs(t, receiveAnswer(t, one).err, tools.ErrQuestionSkipped)
	a.CancelPendingRequests()
	a.CancelPendingRequests()
	require.ErrorIs(t, receiveAnswer(t, two).err, tools.ErrQuestionUnavailable)
	waitForQuestions(t, a, 0)
}

func TestAnswerJobAfterSessionSwitch(t *testing.T) {
	a := newTestApp(t).app
	answer := pendingAnswer(t, a, t.Context(), "independent-job", 1)
	before := a.deps.Sessions.Current().ID
	a.handleNewCommand(nil)
	require.NotEqual(t, before, a.deps.Sessions.Current().ID)
	a.Update(input.SubmitMsg{Text: "/answer"})
	convContains(t, a, "job independent-job")
	a.Update(input.SubmitMsg{Text: "/answer q1 -- --keep 4"})
	require.Equal(t, "--keep 4", receiveAnswer(t, answer).answer.Text)
	require.Empty(t, a.deps.Sessions.Current().Messages)
}
