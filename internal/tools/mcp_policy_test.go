package tools

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
)

type schemaAdapter struct{ stubTool }

func (*schemaAdapter) ServerName() string { return "fixture" }
func (*schemaAdapter) Schema() json.RawMessage {
	return json.RawMessage(`{ "type": "object", "properties": {} }`)
}

func TestMCPBudgetPacksCanonicalSchemasByAlias(t *testing.T) {
	reg := NewRegistry()
	require.False(t, reg.HasMCPTools())
	native := &stubTool{name: "native__name"}
	reg.Register(native)
	require.False(t, reg.HasMCPTools(), "underscores alone must not mark a native tool")
	for _, id := range []string{"C", "B", "A"} {
		tool := &schemaAdapter{stubTool: stubTool{name: id}}
		if id == "B" {
			tool.description = strings.Repeat("long text", 100)
		}
		reg.Register(tool)
	}
	require.True(t, reg.HasMCPTools())
	all := session.MCPPolicy{}
	unrestricted := reg.DefinitionsFor(all)
	require.Equal(t, provider.CanonicalToolDefinitions(reg.Definitions()), unrestricted)
	rows := reg.MCPReport(all)
	require.Len(t, rows, 3)
	require.Equal(t, "A", rows[0].Name)
	require.Equal(t, `{"properties":{},"type":"object"}`, string(unrestricted[0].Parameters))
	cost := EstimateSchemaTokens(unrestricted[:1])
	require.Equal(t, cost, rows[0].Tokens)
	require.Greater(t, rows[1].Tokens, cost*2)
	require.Equal(t, cost, rows[2].Tokens)
	p := session.MCPPolicy{Budget: cost * 2}
	require.Equal(t, []MCPToolStatus{
		{Name: "A", Tokens: cost, Selected: true, Included: true},
		{Name: "B", Tokens: rows[1].Tokens, Selected: true},
		{Name: "C", Tokens: cost, Selected: true, Included: true},
	}, reg.MCPReport(p))
	want := []provider.ToolDefinition{unrestricted[0], unrestricted[2], unrestricted[3]}
	require.Equal(t, want, reg.DefinitionsFor(p))
	require.LessOrEqual(t, EstimateSchemaTokens(want[:2]), p.Budget)
	p.Budget--
	require.Equal(t, []provider.ToolDefinition{unrestricted[0], unrestricted[3]}, reg.DefinitionsFor(p))
	p.Only, p.Names = true, []string{"missing", "C"}
	require.Equal(t, []provider.ToolDefinition{unrestricted[2], unrestricted[3]}, reg.DefinitionsFor(p))
	require.False(t, reg.MCPReport(p)[0].Selected)
	p.Names = nil
	require.Equal(t, unrestricted[3:], reg.DefinitionsFor(p))
	require.Equal(t, unrestricted, reg.DefinitionsFor(all), "one selection cannot mutate another")
}

func TestMCPExposureRequiresOriginalRegistrationAndCurrentBudget(t *testing.T) {
	reg := NewRegistry()
	const name = "server__read"
	tool := &schemaAdapter{stubTool{name: name}}
	reg.Register(tool)
	p := session.MCPPolicy{Budget: reg.MCPReport(session.MCPPolicy{})[0].Tokens}
	_, offer := reg.Offer(p)
	require.True(t, reg.MCPAvailable(name, p, offer))
	require.False(t, reg.MCPAvailable(name, p, MCPExposure{}))
	require.False(t, reg.MCPAvailable(name, session.MCPPolicy{Only: true}, offer))
	reg.Register(&schemaAdapter{stubTool{name: "a"}})
	require.False(t, reg.MCPAvailable(name, p, offer), "new earlier tool consumed the remaining budget")
	require.True(t, reg.Unregister("a"))
	require.True(t, reg.Unregister(name))
	require.False(t, reg.MCPAvailable(name, p, offer))
	reg.Register(tool)
	require.False(t, reg.MCPAvailable(name, p, offer), "reconnect reusing the alias is a new registration")
	_, newOffer := reg.Offer(p)
	require.True(t, reg.MCPAvailable(name, p, newOffer))
	reg.Register(&stubTool{name: name})
	require.False(t, reg.HasMCPTools())
	require.False(t, reg.MCPAvailable(name, p, newOffer))
}

func TestMCPExposureConcurrentReplacement(t *testing.T) {
	reg := NewRegistry()
	none := session.MCPPolicy{Only: true}
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 100 {
			reg.Register(&schemaAdapter{stubTool{name: "mcp__one"}})
			reg.Unregister("mcp__one")
		}
	})
	for range 100 {
		defs, exposure := reg.Offer(none)
		require.Empty(t, defs)
		require.False(t, reg.MCPAvailable("mcp__one", none, exposure))
		for _, item := range reg.MCPReport(none) {
			require.False(t, item.Selected)
			require.False(t, item.Included)
		}
	}
	wg.Wait()
}
