package agent

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
)

func TestWebSearchEvidenceExpiresAfterToolFollowup(t *testing.T) {
	const snippet = "transient result from the test server"
	const link = "https://example.org/guide"
	search := &recordingTool{name: "web_search", approval: true, result: tools.ToolResult{
		Content: snippet, Metadata: map[string]any{"sources": []string{link}},
	}}
	answer := []provider.StreamEvent{{Type: provider.EventTextDelta, TextDelta: "finished"}, {Type: provider.EventDone}}
	p := &scriptedProvider{turns: [][]provider.StreamEvent{questionCalls("web_search"), answer, answer}}
	a, sm, _ := newAgentRig(t, p, search)
	events := collect(a.Run(t.Context(), "research"))
	require.Equal(t, EventDone, events[len(events)-1].Type)
	var sources string
	for _, ev := range events {
		if ev.Type == EventToolCallExecuted {
			sources = ev.ToolResult.Content
		}
	}
	require.Contains(t, sources, link)
	require.NotContains(t, sources, snippet)
	messages := p.lastRequest.Messages
	require.Equal(t, snippet, messages[len(messages)-1].Content)
	raw, err := json.Marshal(sm.Current())
	require.NoError(t, err)
	require.NotContains(t, string(raw), snippet)
	require.NotContains(t, string(raw), link)
	require.NotContains(t, string(raw), "TransientID")
	events = collect(a.Run(t.Context(), "another task"))
	require.Equal(t, EventDone, events[len(events)-1].Type)
	for _, msg := range p.lastRequest.Messages {
		require.NotContains(t, msg.Content, snippet)
	}
}

func TestWebSearchAndRepoMapPolicy(t *testing.T) {
	for _, tc := range []struct {
		profile permissions.Profile
		search  permissions.Decision
	}{
		{permissions.ProfileSafe, permissions.DecisionDeny},
		{permissions.ProfileAsk, permissions.DecisionAsk},
		{permissions.ProfileAuto, permissions.DecisionAsk},
		{permissions.ProfileFull, permissions.DecisionAllow},
	} {
		p := permissions.DefaultPolicy().WithProfile(tc.profile)
		req := permissions.Request{ToolName: "web_search", RequiresApproval: true}
		require.Equal(t, tc.search, p.Decide(req).Decision)
		require.Equal(t, permissions.DecisionDeny, p.WithRule("web_search", permissions.DecisionDeny).Decide(req).Decision)
		require.Equal(t, permissions.DecisionAllow, p.Decide(permissions.Request{ToolName: "repo_map"}).Decision)
	}
}
