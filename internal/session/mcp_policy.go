package session

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
)

// MCPPolicy narrows the tools exposed to a conversation. It never grants
// permission to execute a tool. The zero value preserves legacy sessions.
type MCPPolicy struct {
	Only   bool     `json:"only,omitempty"`   // true with no names explicitly disables every MCP tool
	Names  []string `json:"names,omitempty"`  // exact registered aliases, never patterns
	Budget int      `json:"budget,omitempty"` // zero means no schema token limit
}

const MaxMCPSchemaBudget = 100_000_000

// mcp.ToolAlias sanitizes names and can shorten them with a hash suffix.
// Even the separator may disappear, so never infer provenance from an alias.
var validMCPAlias = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (p MCPPolicy) clone() MCPPolicy {
	p.Names = slices.Clone(p.Names)
	return p
}

func (p *MCPPolicy) normalize() error {
	if p.Budget < 0 || p.Budget > MaxMCPSchemaBudget {
		return fmt.Errorf("MCP schema budget must be between 0 and %d", MaxMCPSchemaBudget)
	}
	if len(p.Names) == 0 {
		p.Names = nil
		return nil
	}
	if !p.Only {
		return errors.New("MCP aliases require an explicit selection")
	}
	slices.Sort(p.Names)
	for i, name := range p.Names {
		if !validMCPAlias.MatchString(name) || (i > 0 && name == p.Names[i-1]) {
			return errors.New("MCP selection requires unique provider-safe aliases")
		}
	}
	return nil
}

// MCPPolicy returns the current preference without copying the transcript.
func (m *Manager) MCPPolicy() MCPPolicy {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.current == nil {
		return MCPPolicy{}
	}
	return m.current.MCPPolicy.clone()
}

// SetMCPPolicy publishes a selection only after the session write succeeds.
// Keep unavailable aliases so a restarted server can recover its selection.
func (m *Manager) SetMCPPolicy(p MCPPolicy) error {
	p = p.clone()
	if err := p.normalize(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current == nil {
		return errors.New("set MCP tools: no current session")
	}
	next := *m.current
	old := next.MCPPolicy
	if old.Only == p.Only && old.Budget == p.Budget && slices.Equal(old.Names, p.Names) {
		return nil
	}
	next.MCPPolicy = p
	next.clearOccupancy()
	next.UpdatedAt = time.Now().UTC()
	if err := writeSessionFile(m.dir, &next); err != nil {
		return err
	}
	m.current = &next
	return nil
}

// A previous request's occupancy is stale after a model or tool-set change.
// Preserve cumulative counts, costs and individual request samples.
func (s *Session) clearOccupancy() {
	s.TokenUsage.ContextTokens = 0
	s.TokenUsage.ContextEstimated = false
	s.TokenUsage.ContextCacheCreation = 0
	s.TokenUsage.ContextCacheRead = 0
}
