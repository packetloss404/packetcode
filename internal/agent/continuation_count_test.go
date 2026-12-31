package agent

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

type followupCounter struct {
	*scriptedProvider
	counted []provider.ChatRequest
}

func (*followupCounter) SupportsInputTokenCount(string) bool { return true }
func (p *followupCounter) CountInputTokens(_ context.Context, req provider.ChatRequest) (int, error) {
	p.counted = append(p.counted, req)
	return 135, nil
}

func TestNativeFollowupCountMatchesSentRequest(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		p := &followupCounter{scriptedProvider: &scriptedProvider{turns: [][]provider.StreamEvent{
			{{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: 0, ID: "a", Name: "lookup", ArgumentsDelta: "{}"}}, {Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: 0}}, {Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 20, OutputTokens: 4}}},
			{{Type: provider.EventTextDelta, TextDelta: "ok"}, {Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 29, OutputTokens: 2}}},
		}}}
		a, sm, _ := newAgentRig(t, p, &recordingTool{name: "lookup"})
		for range DefaultCompactKeep + 4 {
			require.NoError(t, sm.AddMessage(provider.Message{Role: provider.RoleUser, Content: "setup"}))
		}
		ctx := t.Context()
		if enabled {
			ctx = WithContinuationCount(ctx)
		}
		require.NoError(t, errorFrom(collect(a.Run(ctx, "use lookup"))))
		require.Equal(t, 49, sm.Current().TokenUsage.TotalInput)
		if !enabled {
			require.Empty(t, p.counted)
			continue
		}
		require.Len(t, p.counted, 1)
		require.Equal(t, p.lastRequest, p.counted[0])
		require.Equal(t, provider.RoleTool, p.lastRequest.Messages[len(p.lastRequest.Messages)-1].Role)
		require.Len(t, p.lastRequest.Tools, 1)
	}
}
