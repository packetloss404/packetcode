package agent

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
)

type scriptedQuestioner struct {
	calls int
	err   error
}

func (q *scriptedQuestioner) AskUser(context.Context, string, tools.Question) (tools.Answer, error) {
	q.calls++
	return tools.Answer{Text: "literal reply"}, q.err
}

func questionCalls(names ...string) []provider.StreamEvent {
	var out []provider.StreamEvent
	for i, name := range names {
		raw := "{}"
		if name == "ask_user" {
			raw = `{"question":"Which color?"}`
		}
		out = append(out, provider.StreamEvent{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: i, ID: "call-" + name, Name: name}},
			provider.StreamEvent{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{Index: i, ArgumentsDelta: raw}},
			provider.StreamEvent{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: i}})
	}
	return append(out, provider.StreamEvent{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 7, OutputTokens: 4}})
}

func TestAskUserCannotAuthorizeActions(t *testing.T) {
	p := &scriptedProvider{turns: [][]provider.StreamEvent{
		questionCalls("ask_user"),
		questionCalls("execute_command"),
		{{Type: provider.EventTextDelta, TextDelta: "ok"}, {Type: provider.EventDone}},
	}}
	q := &scriptedQuestioner{}
	action := &recordingTool{name: "execute_command", approval: true}
	a, _, _ := newAgentRig(t, p, tools.NewAskUserTool(q, "", nil), action)
	a.SetApprover(AutoReject("no tool grants"))
	a.SetPolicy(permissions.DefaultPolicy().WithRule("ask_user", permissions.DecisionAsk))
	events := collect(a.Run(t.Context(), "ask me"))
	require.Equal(t, EventDone, events[len(events)-1].Type)
	require.Equal(t, 1, q.calls)
	require.Zero(t, atomic.LoadInt32(&action.executed))
	require.JSONEq(t, `{"answer":"literal reply"}`, p.lastRequest.Messages[2].Content)
	require.Contains(t, p.lastRequest.Messages[4].Content, "no tool grants")
}

func TestAskUserNoAnswerStopsBatchWithoutRetry(t *testing.T) {
	for _, mode := range []string{"skipped", "timeout", "denied", "headless"} {
		t.Run(mode, func(t *testing.T) {
			p := &scriptedProvider{turns: [][]provider.StreamEvent{questionCalls("ask_user", "execute_command")}}
			q := &scriptedQuestioner{err: tools.ErrQuestionSkipped}
			action := &recordingTool{name: "execute_command", approval: true}
			a, sm, _ := newAgentRig(t, p, action)
			policy := permissions.DefaultPolicy().WithProfile(permissions.ProfileFull)
			switch mode {
			case "timeout":
				q.err = context.DeadlineExceeded
			case "denied":
				policy = policy.WithRule("ask_user", permissions.DecisionDeny)
			}
			a.SetPolicy(policy)
			if mode != "headless" {
				a.toolRegistry.Register(tools.NewAskUserTool(q, "", nil))
			} else {
				// A provider can still return a tool even when none were offered.
				a.toolRegistry = nil
			}
			events := collect(a.Run(t.Context(), "ask first"))
			last := events[len(events)-1]
			require.Equal(t, EventError, last.Type)
			require.ErrorContains(t, last.Error, "ask_user")
			require.EqualValues(t, 1, atomic.LoadInt32(&p.chatCount))
			require.Zero(t, atomic.LoadInt32(&action.executed))
			if mode == "denied" || mode == "headless" {
				require.Zero(t, q.calls)
			} else {
				require.Equal(t, 1, q.calls)
			}
			cur := sm.Current()
			require.Equal(t, 7, cur.TokenUsage.TotalInput)
			require.Len(t, cur.Messages, 4)
			require.Contains(t, cur.Messages[3].Content, "not run")
		})
	}
}
