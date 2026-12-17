package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestMCPPolicyPersistsPerSessionAndPreservesBilling(t *testing.T) {
	dir := t.TempDir()
	sm := NewManager(dir)
	require.Error(t, sm.SetMCPPolicy(MCPPolicy{Only: true}))
	created, err := sm.New("test", "model")
	require.NoError(t, err)
	checkDefault := func() {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, created.ID+".json"))
		require.NoError(t, err)
		require.NotContains(t, string(data), "mcp_policy")
		require.Equal(t, MCPPolicy{}, sm.MCPPolicy())
	}
	checkDefault()
	require.NoError(t, sm.UpdateUsage(provider.Usage{InputTokens: 1000, CacheReadInputTokens: 500, OutputTokens: 4}, 1, 10))
	before := sm.Current()
	require.Positive(t, before.TokenUsage.ContextTokens)
	selection := MCPPolicy{Only: true, Names: []string{"two__beta", "one__alpha"}, Budget: 1000}
	require.NoError(t, sm.SetMCPPolicy(selection))
	selection.Names[0] = "mutated"
	sm.Current().MCPPolicy.Names[0] = "mutated"
	sm.MCPPolicy().Names[1] = "mutated"
	want := MCPPolicy{Only: true, Names: []string{"one__alpha", "two__beta"}, Budget: 1000}
	require.Equal(t, want, sm.MCPPolicy())
	after := sm.Current()
	require.Zero(t, after.TokenUsage.ContextTokens)
	require.Zero(t, after.TokenUsage.ContextCacheRead)
	require.False(t, after.TokenUsage.ContextEstimated)
	require.Equal(t, before.Cost, after.Cost)
	require.Equal(t, before.ContextSamples, after.ContextSamples)
	require.Equal(t, 1000, after.TokenUsage.TotalInput)
	require.Equal(t, 500, after.TokenUsage.TotalCacheRead)
	require.NoError(t, sm.SetContextTokens(70))
	require.NoError(t, sm.SetMCPPolicy(want))
	require.Equal(t, 70, sm.Current().TokenUsage.ContextTokens, "no-op must preserve the gauge")

	other, err := sm.New("test", "model")
	require.NoError(t, err)
	require.Equal(t, MCPPolicy{}, sm.MCPPolicy())
	require.NoError(t, sm.SetMCPPolicy(MCPPolicy{Only: true}))
	sm = NewManager(dir)
	_, err = sm.Load(other.ID)
	require.NoError(t, err)
	require.Equal(t, MCPPolicy{Only: true}, sm.MCPPolicy())
	_, err = sm.Load(created.ID)
	require.NoError(t, err)
	require.Equal(t, want, sm.MCPPolicy())
	require.NoError(t, sm.SetMCPPolicy(MCPPolicy{}))
	checkDefault()
}

func TestMCPPolicyFollowsForkAndRewindIndependently(t *testing.T) {
	sm := NewManager(t.TempDir())
	_, err := sm.New("test", "model")
	require.NoError(t, err)
	want := MCPPolicy{Only: true, Names: []string{"server__read"}, Budget: 42}
	require.NoError(t, sm.SetMCPPolicy(want))
	require.NoError(t, sm.AddMessage(provider.Message{Role: provider.RoleUser, Content: "one"}))
	before := sm.Current()
	child, err := sm.SaveFork(before, "")
	require.NoError(t, err)
	child.MCPPolicy.Names[0] = "overwritten"
	require.Equal(t, want, before.MCPPolicy)
	rewound, err := sm.Rewind(before.ID, before.UpdatedAt, 0, "", nil)
	require.NoError(t, err)
	require.Equal(t, want, rewound.MCPPolicy)
	require.NoError(t, sm.SetMCPPolicy(MCPPolicy{}))
	for _, id := range []string{child.ID, before.ID} {
		_, err = sm.Load(id)
		require.NoError(t, err)
		require.Equal(t, want, sm.MCPPolicy())
	}
}

func TestMCPPolicyInvalidOrFailedWriteDoesNotBroadenSelection(t *testing.T) {
	dir := t.TempDir()
	sm := NewManager(dir)
	s, err := sm.New("test", "model")
	require.NoError(t, err)
	require.NoError(t, sm.SetMCPPolicy(MCPPolicy{Only: true}))
	before := sm.Current()
	for _, invalid := range []MCPPolicy{
		{Budget: -1}, {Budget: MaxMCPSchemaBudget + 1}, {Names: []string{"a"}},
		{Only: true, Names: []string{"*"}}, {Only: true, Names: []string{"a", "a"}},
		{Only: true, Names: []string{""}}, {Only: true, Names: []string{strings.Repeat("a", 65)}},
		{Only: true, Names: []string{"bad\nname"}},
	} {
		require.Error(t, sm.SetMCPPolicy(invalid))
		require.Equal(t, before, sm.Current())
	}
	path := filepath.Join(dir, s.ID+".json")
	bad := *before
	bad.MCPPolicy = MCPPolicy{Budget: -1}
	data, err := json.Marshal(bad)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))
	_, err = sm.Load(s.ID)
	require.ErrorContains(t, err, "MCP schema budget")
	require.Equal(t, before, sm.Current())
	items, problems, err := sm.ListWithProblems()
	require.NoError(t, err)
	require.Empty(t, items)
	require.Len(t, problems, 1)

	blocker := filepath.Join(dir, "blocker")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	sm.dir = blocker
	require.Error(t, sm.SetMCPPolicy(MCPPolicy{}))
	require.Equal(t, before, sm.Current())
}
