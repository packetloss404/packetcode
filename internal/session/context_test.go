package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestRequestContextBoundedPrivateAndResumable(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	initial, err := m.New("private-provider", "private-model")
	require.NoError(t, err)
	require.NoError(t, m.AddMessage(provider.Message{Role: provider.RoleUser, Content: "private-prompt"}))
	for i := 1; i <= contextSampleLimit+2; i++ {
		require.NoError(t, m.UpdateRequestUsage(provider.Usage{
			InputTokens: 100 + i, OutputTokens: 6, CacheReadInputTokens: 50,
			CacheCreationInputTokens: 10, ReasoningTokens: 4,
		}, 1, 3, RequestContext{Window: 4096, EstimatedInput: 9999}))
	}
	cur := m.Current()
	require.Len(t, cur.ContextSamples, contextSampleLimit)
	require.Equal(t, 103, cur.ContextSamples[0].InputTokens)
	require.Equal(t, 108+contextSampleLimit, cur.TokenUsage.ContextTokens)
	require.False(t, cur.TokenUsage.ContextEstimated)
	cur.ContextSamples[0].InputTokens = 0
	require.Equal(t, 103, m.Current().ContextSamples[0].InputTokens)
	saved, err := os.ReadFile(filepath.Join(dir, initial.ID+".json"))
	require.NoError(t, err)
	var disk struct {
		Samples []map[string]any `json:"context_samples"`
	}
	require.NoError(t, json.Unmarshal(saved, &disk))
	require.Len(t, disk.Samples, contextSampleLimit)
	for _, sample := range disk.Samples {
		for k, v := range sample {
			switch v.(type) {
			case float64, bool:
			default:
				t.Errorf("unexpected diagnostic value for %s: %T", k, v)
			}
		}
	}
	resumed := NewManager(dir)
	loaded, err := resumed.Load(initial.ID)
	require.NoError(t, err)
	require.Equal(t, m.Current().ContextSamples, loaded.ContextSamples)
	loaded.ContextSamples[0].Window = 0
	require.Equal(t, 4096, resumed.Current().ContextSamples[0].Window)
	next, err := resumed.New("different", "model")
	require.NoError(t, err)
	require.Empty(t, next.ContextSamples)
}

func TestContextEstimatesNeverAccumulateAsUsage(t *testing.T) {
	m := NewManager(t.TempDir())
	s, err := m.New("test", "model")
	require.NoError(t, err)
	require.NoError(t, m.UpdateUsage(provider.Usage{InputTokens: 100, OutputTokens: 10, CacheReadInputTokens: 80}, 1, 2))
	original := m.Current()
	require.NoError(t, m.RecordEstimatedContext(RequestContext{Window: 1000, EstimatedInput: 130, EstimatedOutput: 8}))
	cur := m.Current()
	require.Equal(t, 138, cur.TokenUsage.ContextTokens)
	require.True(t, cur.TokenUsage.ContextEstimated)
	require.Zero(t, cur.TokenUsage.ContextCacheRead)
	require.Equal(t, original.Cost, cur.Cost)
	require.Equal(t, 100, cur.TokenUsage.TotalInput)
	require.Equal(t, 10, cur.TokenUsage.TotalOutput)
	require.Equal(t, 80, cur.TokenUsage.TotalCacheRead)
	require.NoError(t, m.UpdateRequestUsage(provider.Usage{OutputTokens: 7}, 1, 2, RequestContext{EstimatedInput: 201}))
	cur = m.Current()
	require.Equal(t, 208, cur.TokenUsage.ContextTokens)
	require.True(t, cur.ContextSamples[2].InputEstimated)
	require.False(t, cur.ContextSamples[2].OutputEstimated)
	require.Equal(t, 100, cur.TokenUsage.TotalInput)
	require.Equal(t, 17, cur.TokenUsage.TotalOutput)
	require.NoError(t, m.SetContextTokens(30))
	loaded, err := m.Load(s.ID)
	require.NoError(t, err)
	require.Equal(t, 30, loaded.TokenUsage.ContextTokens)
	require.True(t, loaded.TokenUsage.ContextEstimated)
	require.Equal(t, cur.ContextSamples, loaded.ContextSamples, "a post-compaction estimate is not a provider request")
	require.NoError(t, m.UpdateUsage(provider.Usage{InputTokens: 46, OutputTokens: 9}, 1, 2))
	require.False(t, m.Current().TokenUsage.ContextEstimated)
	require.Equal(t, 55, m.Current().TokenUsage.ContextTokens)
}
