package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

func goalReply(decision, reason string) []provider.StreamEvent {
	text := fmt.Sprintf(`{"version":1,"decision":%q,"reason":%q}`, decision, reason)
	return []provider.StreamEvent{
		{Type: provider.EventTextDelta, TextDelta: "Result.\n" + loopDecisionOpen[:6]},
		{Type: provider.EventTextDelta, TextDelta: loopDecisionOpen[6:] + text + loopDecisionClose},
		{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 12, OutputTokens: 8}},
	}
}

func TestGoalBoundedFollowups(t *testing.T) {
	progress := goalReply("continue", "fixed first file")
	missing := goalReply("continue", "no receipt")
	missing[2].Usage = nil
	for _, tc := range []struct {
		name, flags, stop string
		replies           [][]provider.StreamEvent
	}{
		{"done", "", "tests passed", [][]provider.StreamEvent{progress, goalReply("stop", "tests passed")}},
		{"repeat", "", "no new progress", [][]provider.StreamEvent{progress, goalReply("continue", "FIXED FIRST FILE")}},
		{"turns", "--turns 1 ", "turn budget reached", [][]provider.StreamEvent{progress}},
		{"tokens", "--tokens 20 ", "token budget reached", [][]provider.StreamEvent{progress}},
		{"missing", "--tokens 100 ", "usage unavailable", [][]provider.StreamEvent{missing}},
		{"malformed", "", "missing progress", [][]provider.StreamEvent{goalReply("maybe", "unclear")}},
		{"blank", "", "missing progress", [][]provider.StreamEvent{goalReply("continue", " ")}},
		{"failure", "", "turn failed", [][]provider.StreamEvent{{{Type: provider.EventError, Error: fmt.Errorf("offline")}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestApp(t)
			a := r.app
			a.agent = agent.New(agent.Config{Registry: r.reg, Session: r.sessions, Tools: a.deps.Tools, CostTracker: r.tracker})
			r.prov.turns = tc.replies
			_, cmd := a.updateInner(input.SubmitMsg{Text: "/goal " + tc.flags + "fix bug --done-when tests pass"})
			require.NotNil(t, cmd)
			newDrainPump(t, a, cmd).RunUntil(5*time.Second, func() bool { return !a.streaming })
			require.False(t, a.streaming)
			require.Equal(t, "tests pass", a.goal.criteria)
			require.Contains(t, a.goal.stopped, tc.stop)
			require.Equal(t, int32(len(tc.replies)), r.prov.turnIdx)
			require.Equal(t, len(tc.replies), a.goal.turns)
			if tc.name == "done" {
				require.NotContains(t, convText(a), loopDecisionOpen)
				require.Equal(t, 40, a.goal.used(r.sessions.Current()))
				a.updateInner(input.SubmitMsg{Text: "/goal status"})
				convContains(t, a, "tests passed")
			}
		})
	}
}

func TestGoalCancellationAndQueue(t *testing.T) {
	for _, bad := range []string{"--tokens 0 work", "--turns -1 work", "--turns 2 --turns 3 work", "task --done-when", "/loop 3s hi"} {
		_, err := parseGoal(strings.Fields(bad))
		require.Error(t, err)
	}
	r := newTestApp(t)
	a := r.app
	g := &goalState{session: r.sessions.Current().ID, turns: 1, maxTurns: 5}
	a.goal = g
	a.lastAgentText = loopDecisionOpen + `{"version":1,"decision":"continue","reason":"found a bug"}` + loopDecisionClose
	a.enqueueTurn(turnOptions{text: "user prompt"}, false)
	require.Nil(t, a.goalDone())
	require.Contains(t, g.stopped, "yielding")
	require.Len(t, a.queuedInputs, 1)
	g.stopped = ""
	a.enqueueTurn(turnOptions{text: "goal followup", goal: g}, true)
	cancelled := false
	a.cancelTurn = func() { cancelled = true }
	a.handleGoal([]string{"stop"})
	require.True(t, cancelled)
	require.False(t, g.running())
	require.Len(t, a.queuedInputs, 1)
	require.Nil(t, a.queuedInputs[0].goal)
}

func TestProviderSummaryControls(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	set := func(s string) { a.updateInner(input.SubmitMsg{Text: "/reasoning " + s}) }
	delta := func(s string, summary bool) {
		a.handleAgentEvent(agent.AgentEvent{Type: agent.EventReasoningDelta, Summary: summary, Text: s})
	}
	delta("hidden summary", true)
	require.NotContains(t, convText(a), "hidden summary")
	set("concise")
	delta("short summary", true)
	delta(strings.Repeat("界", 250)+"hidden ending", true)
	convContains(t, a, "short summary")
	require.Contains(t, convText(a), "…")
	require.NotContains(t, convText(a), "hidden ending")
	require.False(t, a.conversation.Verbose())
	a.conversation.SetVerbose(true)
	delta("private trace", false)
	require.NotContains(t, convText(a), "private trace")
	set("detailed")
	delta(strings.Repeat("x", 265)+"full ending", true)
	a.conversation.SetVerbose(false)
	convContains(t, a, "full ending")
	set("high")
	require.Equal(t, "detailed", a.reasoningMode)
	set("off")
	a.conversation.SetVerbose(true)
	delta("disabled", true)
	delta("raw trace", false)
	require.NotContains(t, convText(a), "disabled")
	require.NotContains(t, convText(a), "raw trace")
	require.Empty(t, r.sessions.Current().Messages)
}

func TestGoalBudgetCoversToolFollowups(t *testing.T) {
	r := newTestApp(t)
	p := &continuationProvider{fakeProvider: r.prov}
	wireAgent(r, p, tools.NewListDirectoryTool(r.tmp))
	require.NoError(t, r.sessions.UpdateUsage(provider.Usage{InputTokens: 900}, 1, 1))
	_, cmd := r.app.handleGoal([]string{"--tokens", "151", "inspect", "project"})
	newDrainPump(t, r.app, cmd).RunUntil(5*time.Second, func() bool { return !r.app.streaming })
	require.False(t, r.app.streaming)
	require.Equal(t, []int{1}, p.seen)
	require.Equal(t, "token budget reached", r.app.goal.stopped)
	require.NoError(t, r.sessions.UpdateUsage(provider.Usage{InputTokens: 400}, 1, 1))
	require.Equal(t, 151, r.app.goal.used(r.sessions.Current()))
}

func TestGoalCancelledDuringNativeCount(t *testing.T) {
	r, p := preflightRig(t)
	_, cmd := r.app.handleGoal([]string{"inspect", "project"})
	require.NotNil(t, r.app.preflight)
	reply := preflightReply(t, cmd)
	r.app.handleGoal([]string{"stop"})
	r.app.updateInner(reply)
	require.Empty(t, p.generated)
	require.False(t, r.app.streaming)
	require.False(t, r.app.goal.running())
}

func TestGoalCompactionUsesBudgetBeforeQueuedTurn(t *testing.T) {
	r := newTestApp(t)
	p := &continuationProvider{fakeProvider: r.prov}
	p.ctxWindow = 1000
	wireAgent(r, p)
	for i := 0; i <= defaultCompactKeep; i++ {
		require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleUser, Content: "history"}))
	}
	require.NoError(t, r.sessions.SetContextTokens(901))
	_, cmd := r.app.handleGoal([]string{"--tokens", "35", "continue"})
	done := waitCompactDone(t, runTeaCmdAsync(cmd), 5*time.Second)
	r.app.updateInner(done)
	require.False(t, r.app.streaming)
	require.Empty(t, r.app.queuedInputs)
	require.Equal(t, "token budget reached", r.app.goal.stopped)
	require.Empty(t, p.seen)
	require.Equal(t, 1, p.compact)
}
