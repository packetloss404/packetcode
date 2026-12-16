package agent

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestSteeringPreservesWholeToolGroup(t *testing.T) {
	p := &gatedToolProvider{started: make(chan struct{}), release: make(chan struct{})}
	a, sm, _ := newAgentRig(t, p, &recordingTool{name: "execute_command"})
	s := &Steering{}
	events := a.RunWithSteering(t.Context(), "original", s)
	select {
	case <-p.started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider stalled")
	}
	require.True(t, s.Submit("use the local tests"))
	close(p.release)
	var applied []string
	for ev := range events {
		require.NoError(t, ev.Error)
		if ev.Type == EventSteered {
			applied = append(applied, ev.Text)
		}
	}
	require.Equal(t, []string{"use the local tests"}, applied)
	m := sm.Current().Messages
	require.Len(t, m, 5)
	require.Equal(t, provider.RoleTool, m[2].Role)
	require.Equal(t, provider.RoleUser, m[3].Role)
	require.Equal(t, applied[0], m[3].Content)
	require.False(t, s.Submit("late"))
}

func TestSteeringFinalAnswerRace(t *testing.T) {
	p := &scriptedProvider{turns: [][]provider.StreamEvent{
		{{Type: provider.EventTextDelta, TextDelta: "first"}, {Type: provider.EventDone}},
		{{Type: provider.EventTextDelta, TextDelta: "revised"}, {Type: provider.EventDone}},
	}}
	a, sm, _ := newAgentRig(t, p)
	s := &Steering{}
	require.True(t, s.Submit("revise"))
	require.True(t, s.Submit("keep it short"))
	for ev := range a.RunWithSteering(t.Context(), "initial", s) {
		require.NoError(t, ev.Error)
	}
	require.Equal(t, int32(2), p.chatCount)
	req := p.lastRequest.Messages
	require.Equal(t, "revise", req[len(req)-2].Content)
	require.Equal(t, "keep it short", req[len(req)-1].Content)
	require.Equal(t, "revised", sm.Current().Messages[4].Content)
	require.False(t, s.Submit("must not leak"))
}

func TestSteeringCancelledDuringRequest(t *testing.T) {
	p := &gatedToolProvider{started: make(chan struct{}), release: make(chan struct{})}
	a, sm, _ := newAgentRig(t, p)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &Steering{}
	events := a.RunWithSteering(ctx, "original", s)
	<-p.started
	require.True(t, s.Submit("new"))
	cancel()
	for ev := range events {
		require.NotEqual(t, EventSteered, ev.Type)
	}
	require.Len(t, sm.Current().Messages, 1)
	require.False(t, s.Submit("late"))
}
