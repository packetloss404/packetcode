package agent

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
)

// An ImageTurn is a snapshot of an explicit send. Neither the filepath nor
// an instruction to reopen it belongs in the saved chat.
type ImageTurn struct {
	Provider provider.Provider
	Model    string
	Session  string
	Images   []provider.Image
}

func (i *ImageTurn) Matches(p provider.Provider, model, session string) bool {
	return i != nil && p != nil && p == i.Provider && model == i.Model && session == i.Session &&
		provider.SupportsVision(p, model)
}

// EvidenceTurn binds one reviewed payload to one chat and destination.
// The prompt, hooks and stored conversation only see a descriptive marker.
type EvidenceTurn struct {
	Provider       provider.Provider
	Model, Session string
	Source         *tools.SourcePreview
}

func (e *EvidenceTurn) Matches(p provider.Provider, model, session string) bool {
	return e != nil && e.Source != nil && p != nil && e.Provider == p && e.Model == model && e.Session == session
}

type evidenceKey struct{}

func WithEvidence(ctx context.Context, e *EvidenceTurn) context.Context {
	return context.WithValue(ctx, evidenceKey{}, e)
}

// Only the current agent goroutine owns these payloads. The session, forks,
// export, compaction and history replay see just ordinary text and a
// non-serialized identifier. Provider call IDs can repeat between turns.
type turnContentKey struct{}
type turnContent struct {
	mcpOffer     tools.MCPExposure
	images       *ImageTurn
	evidence     *EvidenceTurn
	attachmentID uint64
	results      []searchResult
}

type searchResult struct {
	id   uint64
	text string
}

var nextPayloadID atomic.Uint64

func contentFor(ctx context.Context) *turnContent {
	c, _ := ctx.Value(turnContentKey{}).(*turnContent)
	return c
}

func (c *turnContent) rememberSearch(text string) uint64 {
	const maxRecentSearches = 8
	id := nextPayloadID.Add(1)
	if len(c.results) == maxRecentSearches {
		c.results[0] = searchResult{}
		c.results = c.results[1:]
	}
	c.results = append(c.results, searchResult{id, text})
	return id
}

// project mutates only a private request copy. A steering message must
// never inherit an earlier user message's attachments.
func (c *turnContent) project(messages []provider.Message) (foundAttachment bool) {
	if c == nil {
		return false
	}
	for i := range messages {
		m := &messages[i]
		if m.TransientID == 0 {
			continue
		}
		if m.Role == provider.RoleUser && m.TransientID == c.attachmentID {
			if c.images != nil {
				m.Images = c.images.Images
				foundAttachment = true
			}
			if c.evidence != nil {
				m.Content += "\n\n" + c.evidence.Source.Payload()
				foundAttachment = true
			}
		}
		if m.Role == provider.RoleTool && m.Name == "web_search" {
			for _, result := range c.results {
				if m.TransientID == result.id {
					m.Content = result.text
					m.ModelContent = ""
					break
				}
			}
		}
		m.TransientID = 0
	}
	return foundAttachment
}

func (c *turnContent) prepareRequest(p provider.Provider, req *provider.ChatRequest) error {
	if c == nil {
		return nil
	}
	if c.images != nil && !c.images.Matches(p, req.Model, req.SessionID) {
		return errors.New("image destination changed or unavailable. Reattach the images before sending")
	}
	if c.evidence != nil && !c.evidence.Matches(p, req.Model, req.SessionID) {
		return errors.New("evidence destination changed. Preview again")
	}
	found := c.project(req.Messages)
	if !found && c.evidence != nil {
		return errors.New("evidence left the active context. Preview again")
	}
	if !found && c.images != nil {
		return errors.New("original image prompt left the context. Reattach the images to continue")
	}
	return nil
}

// Never spill raw search results into tool output files, session JSON or
// shadow logs. Surface validated source links in the terminal/client.
func searchPreview(result tools.ToolResult) tools.ToolResult {
	sources, _ := result.Metadata["sources"].([]string)
	result.Content = "Web search · untrusted sources"
	if len(sources) == 0 {
		result.Content = "Web search · no matching sources"
	} else {
		result.Content += "\n" + strings.Join(sources, "\n")
	}
	return result
}
