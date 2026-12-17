package agent

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/sugar"
)

func TestProjectGuidanceChangesCachePrefixWithoutMutatingHistory(t *testing.T) {
	prov := &scriptedProvider{slug: sugar.Slug, turns: [][]provider.StreamEvent{
		{{Type: provider.EventDone}}, {{Type: provider.EventDone}},
	}}
	a, sm, _ := newAgentRig(t, prov)
	a.systemPrompt = "base"
	a.sugarCache = SugarCacheConfig{Enabled: true, Mode: provider.SugarCacheAuto}
	for _, block := range []string{"project rules", ""} {
		prompt := a.SetProjectGuidance(block)
		want := "base"
		if block != "" {
			want += "\n\n" + block
		}
		require.Equal(t, want, prompt)
		for _, ev := range collect(a.Run(t.Context(), "task")) {
			require.NoError(t, ev.Error)
		}
		req := prov.lastRequest
		require.Equal(t, want, req.Messages[0].Content)
		require.NotNil(t, req.SugarCache)
		require.Equal(t, provider.CachePrefixFingerprint(want, req.Tools), req.SugarCache.PrefixFingerprint)
		for _, msg := range sm.Current().Messages {
			require.Equal(t, provider.RoleUser, msg.Role)
			require.Equal(t, "task", msg.Content)
		}
	}
}
