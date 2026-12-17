package app

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/anthropic"
	"github.com/packetcode/packetcode/internal/provider/subq"
	"github.com/packetcode/packetcode/internal/ui/components/picker"
)

type controlledModel struct {
	*effortProvider
	limit int
}

func (p *controlledModel) OutputTokenLimit(string) int { return p.limit }

func TestModelOptionsScopedOverrides(t *testing.T) {
	r := newTestApp(t)
	p := &controlledModel{&effortProvider{fakeProvider: r.prov}, 5000}
	wireAgent(r, p)
	require.NoError(t, r.reg.SetActive("fake", "fake-model"))
	a := r.app
	a.updateInner(tea.WindowSizeMsg{Width: 110, Height: 30})
	resolveCmd(t, a, a.openModelPicker())
	open := func() {
		t.Helper()
		_, _ = a.handleKey(tea.KeyMsg{Type: tea.KeyCtrlO})
		require.Equal(t, "model-options", a.picker.ID())
	}
	choose := func(label string) {
		t.Helper()
		open()
		a.picker.SetActive(label)
		require.Equal(t, label, a.picker.CursorID())
		_, cmd := a.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
		_, refresh := a.updateInner(cmd())
		resolveCmd(t, a, refresh)
		require.Equal(t, "model", a.picker.ID())
		require.Equal(t, "fake-model", a.picker.CursorID())
	}
	choose("Effort · ultra")
	choose("Output · 4096 tokens")
	items := generationChoices(p, "fake-model", agent.Generation{})
	require.Len(t, items, 7) // inherit + 3 efforts, inherit + two ceilings
	req, ok := a.agent.PreflightRequest(p, "fake-model", "test")
	require.True(t, ok)
	require.Equal(t, 4096, req.MaxTokens)
	require.Equal(t, "ultra", req.ReasoningEffort)
	require.Equal(t, "low", p.ReasoningEffort("fake-model"))
	require.Empty(t, r.cfg.Providers["fake"].ReasoningEffort)
	sid := r.sessions.Current().ID
	require.Empty(t, a.agent.Generation(sid, p, "fake-mini"))
	require.Empty(t, a.agent.Generation("another-chat", p, "fake-model"))
	require.False(t, a.agent.SetGeneration(sid, p, "fake-model", agent.Generation{MaxTokens: 5001}))
	require.False(t, a.agent.SetGeneration(sid, p, "fake-model", agent.Generation{Effort: "unknown"}))
	a.handleEffortCommand(nil)
	convContains(t, a, "ultra (this chat)")
	p.limit = 3000
	req, _ = a.agent.PreflightRequest(p, "fake-model", "next")
	require.Equal(t, 3000, req.MaxTokens)
	choose("Effort · inherit")
	choose("Output · inherit")
	require.Empty(t, a.agent.Generation(sid, p, "fake-model"))
	open()
	_, cmd := a.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	resolveCmd(t, a, cmd)
	require.Equal(t, "model", a.picker.ID())
	a.picker.Hide()
}

func TestModelOptionsCapabilitiesAndStaleEvents(t *testing.T) {
	r := newTestApp(t)
	require.Empty(t, generationChoices(r.prov, "fake-model", agent.Generation{}))
	items := generationChoices(anthropic.NewWithMaxTokens("", 4096), anthropic.DefaultModel, agent.Generation{})
	require.Len(t, items, 2)
	require.Equal(t, "Output · 1024 tokens", items[1].ID)
	p := subq.New("")
	require.Empty(t, generationChoices(p, "unsupported", agent.Generation{}))
	for _, item := range generationChoices(p, subq.DefaultModel, agent.Generation{}) {
		n := item.Extra.(agent.Generation).MaxTokens
		require.True(t, n == 0 || n >= 16384)
	}
	c := &effortProvider{fakeProvider: r.prov}
	wireAgent(r, c)
	a := r.app
	resolveCmd(t, a, a.openModelPicker())
	a.openModelOptions()
	stale := picker.SelectMsg{Instance: a.picker.Instance(), PickerID: a.picker.ID(), Item: picker.Item{Extra: agent.Generation{Effort: "high"}}}
	r.reg.Register(&effortProvider{fakeProvider: r.prov})
	a.updateInner(stale)
	require.Empty(t, a.agent.Generation(r.sessions.Current().ID, c, "fake-model"))
}

var _ provider.OutputLimiter = (*controlledModel)(nil)
