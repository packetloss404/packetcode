package tools

import (
	"sort"
	"sync"

	"github.com/packetcode/packetcode/internal/provider"
)

// Registry holds the active set of tools. It is safe for concurrent use.
type Registry struct {
	mu    sync.RWMutex
	tools map[string]Tool
	mcp   map[string]*mcpRegistration
}

func NewRegistry() *Registry {
	return &Registry{tools: map[string]Tool{}, mcp: map[string]*mcpRegistration{}}
}

// Register adds (or replaces) a tool by name.
func (r *Registry) Register(t Tool) {
	name := t.Name()
	var mcp *mcpRegistration
	if _, ok := t.(MCPTool); ok {
		// A server's schema is immutable for the life of its adapter.
		defs := provider.CanonicalToolDefinitions([]provider.ToolDefinition{definition(t)})
		mcp = &mcpRegistration{tokens: EstimateSchemaTokens(defs)}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools[name] = t
	if mcp != nil {
		r.mcp[name] = mcp
	} else {
		delete(r.mcp, name)
	}
}

// Unregister removes a tool by name. It returns true when a tool was present.
// Dynamic integrations such as a restarted MCP server use this to replace
// adapters that still point at the previous process.
func (r *Registry) Unregister(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.tools[name]; !ok {
		return false
	}
	delete(r.tools, name)
	delete(r.mcp, name)
	return true
}

// Get returns the named tool.
func (r *Registry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// All returns every registered tool in name-sorted order. Sorting keeps
// the LLM-facing definition list deterministic, which is friendly to
// prompt caching once we add it.
func (r *Registry) All() []Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.tools))
	for n := range r.tools {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]Tool, len(names))
	for i, n := range names {
		out[i] = r.tools[n]
	}
	return out
}

func definition(t Tool) provider.ToolDefinition {
	return provider.ToolDefinition{Name: t.Name(), Description: t.Description(), Parameters: t.Schema()}
}

// Definitions returns the unfiltered registry. Requests and estimates use
// Offer or DefinitionsFor with the active session policy.
func (r *Registry) Definitions() []provider.ToolDefinition {
	tools := r.All()
	out := make([]provider.ToolDefinition, len(tools))
	for i, t := range tools {
		out[i] = definition(t)
	}
	return out
}
