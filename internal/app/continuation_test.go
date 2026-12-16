package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
)

func TestLoopCommandNeedsInterval(t *testing.T) {
	r := newTestApp(t)
	_, cmd := r.app.handleLoopCommand([]string{"/cost"})
	require.Nil(t, cmd)
	require.Empty(t, r.app.loops)
	require.Empty(t, r.app.activeLoopID)
	convContains(t, r.app, "require an interval")
}

func TestLoopUsesFinalReply(t *testing.T) {
	r := newTestApp(t)
	r.app.loops = map[string]*loopState{"loop1": {id: "loop1", mode: loopSelfPaced, body: "do work", maxIters: 25, iterations: 1}}
	r.app.activeLoopID = "loop1"
	r.app.handleAgentEvent(agent.AgentEvent{Type: agent.EventTextDelta, Text: "Checking whether LOOP_DONE is mentioned in the docs."})
	r.app.handleAgentEvent(agent.AgentEvent{Type: agent.EventToolCallProposed, ToolCall: provider.ToolCall{ID: "a", Name: "read_file", Arguments: "{}"}})
	r.app.handleAgentEvent(agent.AgentEvent{Type: agent.EventToolCallExecuted, ToolCall: provider.ToolCall{ID: "a", Name: "read_file"}, ToolResult: tools.ToolResult{Content: "ok"}})
	r.app.handleAgentEvent(agent.AgentEvent{Type: agent.EventTextDelta, Text: `More work needed. <packetcode-loop-decision>{"version":1,"decision":"continue"}</packetcode-loop-decision>`})
	stop, _, valid := parseLoopDecision(r.app.lastAgentText)
	require.True(t, valid)
	require.False(t, stop)
	require.NotContains(t, r.app.lastAgentText, "LOOP_DONE")
	r.app.streaming = true
	r.app.onLoopTurnDone()
	require.Len(t, r.app.loops, 1)
	require.Len(t, r.app.queuedInputs, 1)
}

type continuationProvider struct {
	*fakeProvider
	seen     []int
	compact  int
	deadline time.Duration
	fail     bool
}

func (p *continuationProvider) ChatCompletion(ctx context.Context, r provider.ChatRequest) (<-chan provider.StreamEvent, error) {
	ch := make(chan provider.StreamEvent, 4)
	defer close(ch)
	if len(r.Messages) == 1 && strings.HasPrefix(r.Messages[0].Content, "Summarise") {
		p.compact++
		if d, ok := ctx.Deadline(); ok {
			p.deadline = time.Until(d)
		}
		if p.fail {
			return nil, context.DeadlineExceeded
		}
		ch <- provider.StreamEvent{Type: provider.EventTextDelta, TextDelta: "go: first step done"}
		ch <- provider.StreamEvent{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 31, OutputTokens: 4}}
		return ch, nil
	}
	p.seen = append(p.seen, len(r.Messages))
	if p.compact > 0 {
		ch <- provider.StreamEvent{Type: provider.EventTextDelta, TextDelta: "complete"}
		ch <- provider.StreamEvent{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 500, OutputTokens: 1}}
		return ch, nil
	}
	if len(r.Messages) > 12 {
		return nil, errors.New("synthetic context overflow")
	}
	i := len(p.seen)
	ch <- provider.StreamEvent{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: 0, ID: fmt.Sprint(i), Name: "list_directory"}}
	ch <- provider.StreamEvent{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{Index: 0, ArgumentsDelta: fmt.Sprintf(`{"path":".","max_entries":%d}`, i)}}
	ch <- provider.StreamEvent{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: 0}}
	ch <- provider.StreamEvent{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: i * 150, OutputTokens: 1}}
	return ch, nil
}

func TestMidturnContextCompactsWithoutToolReplay(t *testing.T) {
	r := newTestApp(t)
	p := &continuationProvider{fakeProvider: r.prov}
	p.ctxWindow = 1000
	wireAgent(r, p, tools.NewListDirectoryTool(r.tmp))
	r.app.resize(90, 30)
	_, cmd := r.app.startTurn("go", true)
	newDrainPump(t, r.app, cmd).RunUntil(10*time.Second, func() bool { return !r.app.streaming })
	require.False(t, r.app.streaming)

	require.False(t, r.app.turnFailed)
	require.Equal(t, 1, p.compact)
	require.Equal(t, []int{1, 3, 5, 7, 9, 11, 11}, p.seen)
	cur := r.sessions.Current()
	require.Equal(t, 3150+31+500, cur.TokenUsage.TotalInput)
	require.Equal(t, 6+4+1, cur.TokenUsage.TotalOutput)
	require.Contains(t, cur.Messages[0].Content, "first step done")
	for i := 1; i <= 9; i += 2 {
		require.Len(t, cur.Messages[i].ToolCalls, 1)
		require.Equal(t, cur.Messages[i].ToolCalls[0].ID, cur.Messages[i+1].ToolCallID)
	}
}

func TestQueueResumeAfterAutoSummaryDeadline(t *testing.T) {
	r := newTestApp(t)
	p := &continuationProvider{fakeProvider: r.prov, fail: true}
	p.ctxWindow = 1000
	wireAgent(r, p)
	for i := 0; i <= defaultCompactKeep; i++ {
		require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleUser, Content: "history"}))
	}
	require.NoError(t, r.sessions.SetContextTokens(901))
	_, cmd := r.app.startTurn("more", true)
	done := waitCompactDone(t, runTeaCmdAsync(cmd), 5*time.Second)
	r.app.handleCompactDone(done)
	require.True(t, r.app.queuePaused)
	require.Zero(t, p.deadline)
	convContains(t, r.app, "provider deadline exceeded")
	_, cmd = r.app.handleQueueCommand([]string{"resume"})
	newDrainPump(t, r.app, cmd).RunUntil(5*time.Second, func() bool { return !r.app.streaming })
	require.False(t, r.app.queuePaused)
	require.False(t, r.app.streaming)
	require.Equal(t, 1, p.compact)
	require.Equal(t, []int{12}, p.seen)
	require.Equal(t, "complete", r.sessions.Current().Messages[12].Content)
}
