package tools

import (
	"maps"
	"slices"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
)

// MCPTool is implemented by the MCP adapter. An alias alone cannot
// distinguish a server tool from a built-in, even if it contains "__".
type MCPTool interface {
	Tool
	ServerName() string
}

type MCPToolStatus struct {
	Name     string
	Tokens   int
	Selected bool // allowed by the name filter
	Included bool // also fits within the remaining budget
}

// HasMCPTools tests whether a session filter could affect the active registry.
func (r *Registry) HasMCPTools() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.mcp) > 0
}

// EstimateSchemaTokens follows the local context heuristic, including the
// framing for each declaration. It never contributes to provider billing.
func EstimateSchemaTokens(defs []provider.ToolDefinition) int {
	n := 0
	for _, d := range defs {
		n += len(d.Name) + len(d.Description) + len(d.Parameters) + 8
	}
	if n == 0 {
		return 0
	}
	return n/3 + 1
}

// A reconnect changes the registration identity even for an unchanged
// alias. Never transfer a pending approval to a replacement server.
type mcpRegistration struct{ tokens int }

// MCPExposure identifies exactly the MCP registrations offered in a request.
// The zero value exposes none (including on models without tool support).
type MCPExposure struct{ offered map[string]*mcpRegistration }

// selectMCPLocked packs complete schemas in alias order. A large declaration
// can be skipped without starving smaller tools later in the list. Each
// estimate rounds separately, so the combined estimate cannot exceed the cap.
func (r *Registry) selectMCPLocked(p session.MCPPolicy, report *[]MCPToolStatus) MCPExposure {
	if len(r.mcp) == 0 {
		return MCPExposure{}
	}
	only := make(map[string]bool, len(p.Names))
	for _, name := range p.Names {
		only[name] = true
	}
	out := MCPExposure{offered: make(map[string]*mcpRegistration)}
	remaining := p.Budget
	for _, name := range slices.Sorted(maps.Keys(r.mcp)) {
		entry := r.mcp[name]
		selected := !p.Only || only[name]
		included := selected && (p.Budget == 0 || entry.tokens <= remaining)
		if included {
			out.offered[name] = entry
			if p.Budget > 0 {
				remaining -= entry.tokens
			}
		}
		if report != nil {
			*report = append(*report, MCPToolStatus{Name: name, Tokens: entry.tokens, Selected: selected, Included: included})
		}
	}
	return out
}

func (r *Registry) MCPReport(p session.MCPPolicy) []MCPToolStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var rows []MCPToolStatus
	r.selectMCPLocked(p, &rows)
	return rows
}

// Offer takes one consistent snapshot without removing anything from the
// shared registry. The model and execution guard use the same selection.
func (r *Registry) Offer(p session.MCPPolicy) ([]provider.ToolDefinition, MCPExposure) {
	r.mu.RLock()
	exposure := r.selectMCPLocked(p, nil)
	active := make([]Tool, 0, len(r.tools))
	for name, t := range r.tools {
		if r.mcp[name] == nil || exposure.offered[name] != nil {
			active = append(active, t)
		}
	}
	r.mu.RUnlock()
	defs := make([]provider.ToolDefinition, 0, len(active))
	for _, t := range active {
		defs = append(defs, definition(t))
	}
	return provider.CanonicalToolDefinitions(defs), exposure
}

func (r *Registry) DefinitionsFor(p session.MCPPolicy) []provider.ToolDefinition {
	defs, _ := r.Offer(p)
	return defs
}

// SameMCPOffer reports whether the last request's schemas still describe
// the next tool round. A restarted server can replace a schema in place.
func (r *Registry) SameMCPOffer(p session.MCPPolicy, previous MCPExposure) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return maps.Equal(previous.offered, r.selectMCPLocked(p, nil).offered)
}

// MCPAvailable checks the original offer and the current registry/policy.
// Newly connected tools must wait for the next model request.
func (r *Registry) MCPAvailable(name string, p session.MCPPolicy, exposure MCPExposure) bool {
	entry := exposure.offered[name]
	if entry == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.mcp[name] == entry && r.selectMCPLocked(p, nil).offered[name] == entry
}
