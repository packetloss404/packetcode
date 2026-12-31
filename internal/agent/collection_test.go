package agent

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/tools"
)

type collectionSpawner struct {
	tools.JobSpawner
	finish func(bool) error
}

func (s collectionSpawner) CollectResults(context.Context, tools.JobCollectRequest) (tools.JobCollection, error) {
	return tools.JobCollection{
		Results: []tools.JobWaitResult{{JobID: "child", State: "failed", Error: "tests failed"}},
		Finish:  s.finish,
	}, nil
}

func TestCollectAcknowledgesOnlySavedToolMessages(t *testing.T) {
	dir := t.TempDir()
	parent := session.NewManager(dir)
	chat, err := parent.New("scripted", "model")
	require.NoError(t, err)

	// A second writer makes the parent's first save conflict.
	other := session.NewManager(dir)
	_, err = other.Load(chat.ID)
	require.NoError(t, err)
	require.NoError(t, other.AddMessage(provider.Message{Role: provider.RoleUser, Content: "other edit"}))

	var outcomes []bool
	spawner := collectionSpawner{finish: func(delivered bool) error {
		outcomes = append(outcomes, delivered)
		saved, err := session.NewManager(dir).Load(chat.ID)
		require.NoError(t, err)
		if delivered {
			require.Len(t, saved.Messages, 2)
			require.Equal(t, provider.RoleTool, saved.Messages[1].Role)
			require.Contains(t, saved.Messages[1].Content, "tests failed")
		} else {
			require.Len(t, saved.Messages, 1)
		}
		return nil
	}}
	reg := tools.NewRegistry()
	reg.Register(tools.NewCollectAgentResultsTool(spawner, "parent", 1))
	a := New(Config{Tools: reg, Session: parent})
	call := provider.ToolCall{ID: "collect", Name: "collect_agent_results", Arguments: "{}"}
	events := make(chan AgentEvent, 8)
	_, err = a.handleToolCall(t.Context(), call, events, nil, tools.MCPExposure{})
	require.ErrorIs(t, err, session.ErrSessionChanged)
	require.Equal(t, []bool{false}, outcomes)
	_, err = parent.Load(chat.ID)
	require.NoError(t, err)
	got, err := a.handleToolCall(t.Context(), call, events, nil, tools.MCPExposure{})
	require.NoError(t, err)
	require.True(t, got.failed)
	require.Equal(t, []bool{false, true}, outcomes)
}
