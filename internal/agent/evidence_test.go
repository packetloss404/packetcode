package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
)

type limitedSourceProvider struct {
	*scriptedProvider
	window int
}

func (p *limitedSourceProvider) PrepareModel(context.Context, string) { p.window = 128 }
func (p *limitedSourceProvider) ContextWindow(string) int             { return p.window }

func TestSourceChecksPreparedWindowBeforeDispatch(t *testing.T) {
	for _, job := range []bool{true, false} {
		p := &limitedSourceProvider{&scriptedProvider{}, 100_000}
		a, sm, _ := newAgentRig(t, p)
		a.pinnedReview = job
		ctx := t.Context()
		text := strings.Repeat("marker ", 600)
		if !job {
			ctx = WithEvidence(ctx, &EvidenceTurn{Session: sm.Current().ID, Provider: p, Model: "scripted-model", Source: &tools.SourcePreview{Excerpts: []tools.SourceExcerpt{{Text: text}}}})
			text = "ask"
		}
		err := errorFrom(collect(a.Run(ctx, text)))
		require.ErrorContains(t, err, "estimated context window")
		require.Zero(t, p.chatCount)
	}
}

func TestEvidencePersistsOnlyOnToolContinuation(t *testing.T) {
	p := &scriptedProvider{turns: [][]provider.StreamEvent{
		{{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: 0, ID: "c", Name: "lookup", ArgumentsDelta: "{}"}}, {Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: 0}}, {Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 9, OutputTokens: 4}}},
		{{Type: provider.EventTextDelta, TextDelta: "ok"}, {Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 24, OutputTokens: 1}}},
	}}
	a, sm, _ := newAgentRig(t, p, &recordingTool{name: "lookup"})
	src := &tools.SourcePreview{Excerpts: []tools.SourceExcerpt{{Text: "transient-marker"}}}
	ctx := WithEvidence(t.Context(), &EvidenceTurn{Provider: p, Session: sm.Current().ID, Model: "scripted-model", Source: src})
	require.NoError(t, errorFrom(collect(a.Run(ctx, "ask"))))
	require.EqualValues(t, 2, p.chatCount)
	var seen int
	for _, m := range p.lastRequest.Messages {
		seen += strings.Count(m.Content, src.Payload())
	}
	require.Equal(t, 1, seen)
	for _, m := range sm.Current().Messages {
		require.NotContains(t, m.Content, "transient-marker")
	}
}

type unknownSourceWindow struct{ *limitedSourceProvider }

func (*unknownSourceWindow) NeedsModelPreparation() bool { return true }
func (*unknownSourceWindow) CachedModel(string) provider.Model {
	return provider.Model{ContextWindow: 128_000, Catalog: provider.CatalogInfo{ToolsReported: true}}
}

func TestSourceRejectsUnconfirmedFallbackWindow(t *testing.T) {
	for _, job := range []bool{true, false} {
		p := &unknownSourceWindow{&limitedSourceProvider{&scriptedProvider{}, 128_000}}
		a, sm, _ := newAgentRig(t, p)
		a.pinnedReview = job
		ctx := t.Context()
		if !job {
			src := &tools.SourcePreview{Excerpts: []tools.SourceExcerpt{{Text: "tiny source"}}}
			ctx = WithEvidence(ctx, &EvidenceTurn{Provider: p, Session: sm.Current().ID, Model: "scripted-model", Source: src})
		}
		err := errorFrom(collect(a.Run(ctx, "tiny source")))
		require.ErrorContains(t, err, "unconfirmed model limits")
		require.Zero(t, p.chatCount)
	}
}
