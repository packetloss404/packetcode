package app

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/hooks"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

type preflightProvider struct {
	*fakeProvider
	count              func(context.Context) (int, error)
	counted, generated chan provider.ChatRequest
}

func (p *preflightProvider) SupportsInputTokenCount(model string) bool { return model == "hang-model" }
func (p *preflightProvider) CountInputTokens(ctx context.Context, req provider.ChatRequest) (int, error) {
	p.counted <- req
	return p.count(ctx)
}
func (p *preflightProvider) ChatCompletion(ctx context.Context, req provider.ChatRequest) (<-chan provider.StreamEvent, error) {
	p.generated <- req
	return p.fakeProvider.ChatCompletion(ctx, req)
}

func preflightRig(t *testing.T) (*testAppRig, *preflightProvider) {
	t.Helper()
	r := newTestApp(t)
	p := &preflightProvider{
		fakeProvider: r.prov,
		count:        func(context.Context) (int, error) { return 200, nil },
		counted:      make(chan provider.ChatRequest, 4), generated: make(chan provider.ChatRequest, 4),
	}
	p.ctxWindow = 1000
	p.supportsTools = true
	p.turns = [][]provider.StreamEvent{
		{{Type: provider.EventTextDelta, TextDelta: "response"}, {Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 234, OutputTokens: 5}}},
		{{Type: provider.EventTextDelta, TextDelta: "next"}, {Type: provider.EventDone}},
	}
	wireAgent(r, p, r.app.deps.Tools.All()...)
	r.app.deps.SystemPrompt = "test instructions"
	r.app.agent = agent.New(agent.Config{Registry: r.reg, Session: r.sessions, Tools: r.app.deps.Tools, SystemPrompt: r.app.deps.SystemPrompt})
	r.app.deps.Config.Behavior.NativeTokenCount = true
	var history []provider.Message
	for i := 0; i <= defaultCompactKeep; i++ {
		history = append(history, provider.Message{Role: provider.RoleUser, Content: "history"})
	}
	history = append(history,
		provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "abc", Name: "write_file", Arguments: "{}"}}},
		provider.Message{Role: provider.RoleTool, ToolCallID: "abc", Name: "write_file", Content: strings.Repeat("private-local-copy", 1000), ModelContent: "model excerpt"})
	require.NoError(t, r.sessions.ReplaceMessages(history))
	require.NoError(t, r.sessions.SetContextTokens(100))
	return r, p
}

func preflightReply(t *testing.T, cmd tea.Cmd) preflightDoneMsg {
	t.Helper()
	msgs := runTeaCmdAsync(cmd)
	deadline := time.After(testwait.Timeout(time.Second))
	for {
		select {
		case msg := <-msgs:
			if result, ok := msg.(preflightDoneMsg); ok {
				return result
			}
		case <-deadline:
			t.Fatal("no preflight reply")
		}
	}
}

func TestPreflightUsesProjectedRequestAndNativeDecision(t *testing.T) {
	r, p := preflightRig(t)
	r.app.planMode = true
	require.NoError(t, r.sessions.SetContextTokens(950))
	before := r.sessions.Current()
	_, cmd := r.app.startTurn("new message", true)
	require.True(t, r.app.streaming)
	require.Empty(t, p.counted, "the update loop must not call the provider")
	result := preflightReply(t, cmd)
	require.Equal(t, 200, result.tokens)
	require.Equal(t, before, r.sessions.Current(), "preflight must not mutate the session")
	require.Empty(t, p.generated)
	counted := <-p.counted
	require.Equal(t, "test instructions", counted.Messages[0].Content)
	require.Equal(t, "model excerpt", counted.Messages[len(counted.Messages)-2].Content)
	require.Equal(t, planModeInstruction+"new message", counted.Messages[len(counted.Messages)-1].Content)
	require.NotEmpty(t, counted.Tools)
	r.app.input.SetValue("draft")
	_, cmd = r.app.Update(result)
	require.Equal(t, "draft", r.app.input.Value())
	pump := newDrainPump(t, r.app, cmd)
	pump.RunUntil(testwait.Timeout(time.Second), func() bool { return !r.app.streaming })
	require.False(t, r.app.streaming)
	require.Len(t, p.generated, 1)
	sent := <-p.generated
	require.Equal(t, counted.Messages, sent.Messages)
	require.Equal(t, counted.Tools, sent.Tools)
	require.Equal(t, counted.Model, sent.Model)
	require.Len(t, r.sessions.Current().ContextSamples, 1)
	require.Equal(t, 239, r.sessions.Current().TokenUsage.ContextTokens)
	require.Equal(t, 234, r.sessions.Current().TokenUsage.TotalInput)
}

func TestPreflightCompactionKeepsQueueOrder(t *testing.T) {
	r, p := preflightRig(t)
	p.count = func(context.Context) (int, error) { return 800, nil }
	_, cmd := r.app.startTurn("first", true)
	result := preflightReply(t, cmd)
	r.app.Update(input.SubmitMsg{Text: "second"})
	_, compact := r.app.Update(result)
	require.NotEmpty(t, r.app.queuedInputs)
	require.Equal(t, r.sessions.Current().ID, r.app.queuedInputs[0].CompactSessionID)
	require.Len(t, r.app.queuedInputs, 2)
	require.Equal(t, "first", r.app.queuedInputs[0].Text)
	require.Equal(t, "second", r.app.queuedInputs[1].Text)
	r.app.handleQueueCommand([]string{"drop", "2"})
	pump := newDrainPump(t, r.app, compact)
	pump.RunUntil(testwait.Timeout(time.Second), func() bool { return !r.app.streaming })
	require.False(t, r.app.streaming)
	require.Len(t, p.counted, 1, "the deferred prompt must not recursively count")
	require.Len(t, p.generated, 2, "one summary and one user request")
	<-p.generated
	sent := <-p.generated
	require.Equal(t, "first", sent.Messages[len(sent.Messages)-1].Content)
}

func TestPreflightFailuresUseLocalDecision(t *testing.T) {
	for _, mode := range []string{"error", "invalid", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			r, p := preflightRig(t)
			p.count = func(ctx context.Context) (int, error) {
				switch mode {
				case "deadline":
					<-ctx.Done()
					return 999, ctx.Err()
				case "invalid":
					return -1, nil
				default:
					return 999, errors.New("private error body")
				}
			}
			_, cmd := r.app.startTurn("continue", true)
			var reply preflightDoneMsg
			if mode == "deadline" {
				reply = countBeforeTurn(r.app.preflight, p, provider.ChatRequest{}, time.Millisecond)().(preflightDoneMsg)
			} else {
				reply = preflightReply(t, cmd)
			}
			require.Zero(t, reply.tokens)
			_, cmd = r.app.Update(reply)
			pump := newDrainPump(t, r.app, cmd)
			pump.RunUntil(testwait.Timeout(time.Second), func() bool { return !r.app.streaming })
			require.False(t, r.app.streaming)
			require.Len(t, p.generated, 1)
			require.Len(t, p.counted, 1)
			convContains(t, r.app, "Using the local estimate")
		})
	}
}

func TestPreflightNeverSubmitsStaleOrCanceledInput(t *testing.T) {
	for _, mode := range []string{"buffered cancel", "model", "session"} {
		t.Run(mode, func(t *testing.T) {
			r, p := preflightRig(t)
			_, cmd := r.app.startTurn("must not send", true)
			reply := preflightReply(t, cmd)
			switch mode {
			case "buffered cancel":
				r.app.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
			case "model":
				require.NoError(t, r.reg.SetActive(p.Slug(), "different"))
			case "session":
				_, err := r.sessions.New(p.Slug(), "hang-model")
				require.NoError(t, err)
			}
			r.app.Update(reply)
			r.app.Update(reply)
			require.False(t, r.app.streaming)
			require.Nil(t, r.app.preflight)
			require.Nil(t, r.app.cancelTurn)
			require.Empty(t, p.generated)
			require.Empty(t, r.sessions.Current().ContextSamples)
			require.Zero(t, atomic.LoadInt32(&p.turnIdx))
		})
	}
}

func TestPreflightSkippedWhenIneligible(t *testing.T) {
	for _, mode := range []string{"disabled", "short history", "unknown window", "prompt hook", "model", "loop"} {
		t.Run(mode, func(t *testing.T) {
			r, p := preflightRig(t)
			opt := turnOptions{text: "hello", display: "hello", emitUser: true}
			switch mode {
			case "disabled":
				r.app.deps.Config.Behavior.NativeTokenCount = false
			case "short history":
				require.NoError(t, r.sessions.ReplaceMessages(nil))
			case "unknown window":
				p.ctxWindow = 0
			case "prompt hook":
				r.app.deps.Hooks = hooks.New(config.HooksConfig{UserPromptSubmit: []config.HookConfig{{Command: "unused"}}}, t.TempDir())
			case "model":
				require.NoError(t, r.reg.SetActive(p.Slug(), "chat-only"))
			case "loop":
				opt.sourceLoopID = "loop"
			}
			require.Nil(t, r.app.startPreflight(opt, opt.text, nil))
			require.Nil(t, r.app.preflight)
			require.False(t, r.app.streaming)
			require.Empty(t, p.counted)
		})
	}
}

func TestPreflightCancelInFlight(t *testing.T) {
	r, p := preflightRig(t)
	p.count = func(ctx context.Context) (int, error) {
		<-ctx.Done()
		return 0, ctx.Err()
	}
	_, cmd := r.app.startTurn("first", true)
	msgs := runTeaCmdAsync(cmd)
	select {
	case <-p.counted:
	case <-time.After(testwait.Timeout(time.Second)):
		t.Fatal("count did not start")
	}
	r.app.Update(input.SubmitMsg{Text: "second"})
	r.app.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
	r.app.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
	require.True(t, r.app.streaming)
	require.True(t, r.app.queuePaused)
	require.Len(t, r.app.queuedInputs, 2)
	require.Equal(t, "first", r.app.queuedInputs[0].Text)
	require.Empty(t, r.app.queuedInputs[0].CompactSessionID)
	require.Equal(t, "second", r.app.queuedInputs[1].Text)
	deadline := time.After(testwait.Timeout(time.Second))
	for {
		select {
		case msg := <-msgs:
			if reply, ok := msg.(preflightDoneMsg); ok {
				r.app.Update(reply)
				require.False(t, r.app.streaming)
				require.Len(t, r.app.queuedInputs, 2)
				require.True(t, r.app.queuePaused)
				require.Empty(t, p.generated)
				require.Empty(t, r.sessions.Current().ContextSamples)
				return
			}
		case <-deadline:
			t.Fatal("cancellation did not drain the count")
		}
	}
}

func TestPreflightFailureStillCompacts(t *testing.T) {
	r, p := preflightRig(t)
	p.count = func(context.Context) (int, error) { return 0, provider.ErrTokenCountUnavailable }
	require.NoError(t, r.sessions.SetContextTokens(850))
	_, cmd := r.app.startTurn("first", true)
	_, compact := r.app.Update(preflightReply(t, cmd))
	require.NotEmpty(t, r.app.queuedInputs)
	require.Equal(t, r.sessions.Current().ID, r.app.queuedInputs[0].CompactSessionID)
	pump := newDrainPump(t, r.app, compact)
	pump.RunUntil(testwait.Timeout(time.Second), func() bool { return !r.app.streaming })
	require.False(t, r.app.streaming)
	require.Len(t, p.generated, 2)
	require.Len(t, p.counted, 1)
}

func TestPreflightHonorsAgentPromptHook(t *testing.T) {
	r, p := preflightRig(t)
	r.app.agent = agent.New(agent.Config{
		Registry: r.reg, Session: r.sessions, Tools: r.app.deps.Tools,
		Hooks: hooks.New(config.HooksConfig{UserPromptSubmit: []config.HookConfig{{Command: "unused"}}}, t.TempDir()),
	})
	require.Nil(t, r.app.startPreflight(turnOptions{}, "private", nil))
	require.Empty(t, p.counted)
}
