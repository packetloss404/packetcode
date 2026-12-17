package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubTool struct {
	name        string
	approval    bool
	description string
}

func (s *stubTool) Name() string            { return s.name }
func (s *stubTool) Description() string     { return s.description }
func (s *stubTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (s *stubTool) RequiresApproval() bool  { return s.approval }
func (s *stubTool) Execute(ctx context.Context, params json.RawMessage) (ToolResult, error) {
	return ToolResult{Content: "ok"}, nil
}

func TestRegistry_RegisterAndGet(t *testing.T) {
	r := NewRegistry()
	r.Register(&stubTool{name: "alpha"})
	r.Register(&stubTool{name: "beta"})

	got, ok := r.Get("alpha")
	require.True(t, ok)
	assert.Equal(t, "alpha", got.Name())

	_, ok = r.Get("missing")
	assert.False(t, ok)
}

func TestRegistry_Unregister(t *testing.T) {
	r := NewRegistry()
	r.Register(&stubTool{name: "dynamic"})

	assert.True(t, r.Unregister("dynamic"))
	assert.False(t, r.Unregister("dynamic"))
	_, ok := r.Get("dynamic")
	assert.False(t, ok)
}

func TestRegistry_AllSorted(t *testing.T) {
	r := NewRegistry()
	r.Register(&stubTool{name: "zeta"})
	r.Register(&stubTool{name: "alpha"})
	r.Register(&stubTool{name: "mu"})

	names := []string{}
	for _, t := range r.All() {
		names = append(names, t.Name())
	}
	assert.Equal(t, []string{"alpha", "mu", "zeta"}, names)
}

func TestRegistry_DefinitionsTranslate(t *testing.T) {
	r := NewRegistry()
	r.Register(&stubTool{name: "read", description: "read a file"})
	defs := r.Definitions()
	require.Len(t, defs, 1)
	assert.Equal(t, "read", defs[0].Name)
	assert.Equal(t, "read a file", defs[0].Description)
	assert.JSONEq(t, `{"type":"object"}`, string(defs[0].Parameters))
}
