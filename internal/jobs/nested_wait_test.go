package jobs

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
)

func TestNestedWaitYieldsWorkerSlot(t *testing.T) {
	for _, slots := range []int{1, 2} {
		p := &scriptedProvider{turns: [][]provider.StreamEvent{
			{{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: 0, ID: "c1", Name: "spawn_agent"}}, {Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{Index: 0, ArgumentsDelta: `{"prompt":"child","wait":true}`}}, {Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: 0}}, {Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}}},
			{{Type: provider.EventTextDelta, TextDelta: "answer2"}, {Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}}},
			{{Type: provider.EventTextDelta, TextDelta: "answer3"}, {Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}}},
		}}
		mgr, _ := newTestManager(t, p, func(c *Config) { c.MaxDepth = 2; c.MaxConcurrent = slots })
		mgr.SetSpawnToolFactory(func(id string, depth int, write bool) tools.Tool {
			st := tools.NewBackgroundSpawnAgentTool(mgr.AsToolsSpawner(), id, depth, write).(*tools.SpawnAgentTool)
			st.WaitTimeout = 3 * time.Second
			return st
		})
		parent, err := mgr.Spawn(SpawnRequest{Prompt: "parent"})
		require.Nil(t, err)
		waitFor(t, 5*time.Second, "both finished", func() bool {
			jobs := mgr.List()
			return len(jobs) == 2 && jobs[0].State.IsTerminal() && jobs[1].State.IsTerminal()
		})
		msgs, ok := mgr.Transcript(parent.ID)
		require.True(t, ok)
		var seen bool
		for _, m := range msgs {
			if m.Role == provider.RoleTool {
				seen = true
				require.Contains(t, m.Content, "answer2")
				require.NotContains(t, m.Content, "timed out")
			}
		}
		require.True(t, seen)
	}
}
