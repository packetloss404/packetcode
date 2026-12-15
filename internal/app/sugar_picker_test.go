package app

import (
	"bufio"
	"bytes"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/sugar"
	"github.com/packetcode/packetcode/internal/ui/components/picker"
)

func TestSugarPickerSectionsRetainExplicitIDs(t *testing.T) {
	r := newTestApp(t)
	p := sugar.New("test-key")
	r.reg.Register(p)
	const id = "sugar/subq/subq-savant-1.4"
	ms := []provider.Model{
		{ID: "sugar/conduit", Catalog: provider.CatalogInfo{Rank: 3, Kind: "conduit", Preview: true, Billing: "varies"}},
		{ID: id, DisplayName: "Savant", ContextWindow: 4_000_000, SupportsTools: true, Catalog: provider.CatalogInfo{Rank: 2, Kind: "direct", Preview: true, Billing: "metered", ContextReported: true, ToolsReported: true, UseCase: "Long context", MaxOutputTokens: 8192}},
		{ID: "sugar/glm", Catalog: provider.CatalogInfo{Rank: 1, Kind: "stable", Featured: true, Billing: "allowance", SupportsZDR: true}},
	}
	require.NoError(t, r.reg.SetActive("sugar", id))
	r.reg.SetCachedModels("sugar", ms)
	r.app.width, r.app.height = 120, 36
	_ = r.app.openModelPicker() // Show the cached catalog without dialing a service.
	m := r.app.picker
	require.Equal(t, id, m.CursorID())
	view := m.View()
	for _, s := range []string{"All models", "Featured", "Conduit Auto", "Preview", "Metered", "4M context", "Output cap 8192", "Long context", "tools"} {
		require.Contains(t, view, s)
	}
	require.NotContains(t, view, "free")
	for _, want := range []string{"sugar/glm", "sugar/conduit", id} {
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
		require.Equal(t, want, m.CursorID())
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("long context")})
	require.Equal(t, id, m.CursorID())
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	require.Empty(t, m.CursorID())
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	require.Nil(t, cmd)
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Resize(52, 15)
	require.Contains(t, m.View(), "Preview")
	require.Contains(t, m.View(), "Metered")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)
	require.Equal(t, id, cmd().(picker.SelectMsg).Item.ID)
	require.Equal(t, "sugar/conduit", ms[0].ID)
	var out bytes.Buffer
	chosen, err := promptModel(bufio.NewReader(strings.NewReader("metered\n1\n")), &out, ms)
	require.NoError(t, err)
	require.Equal(t, id, chosen)
	require.Contains(t, out.String(), "1) sugar/conduit")
	require.NotContains(t, out.String(), "free")

	ms[2].Catalog.Billing = "metered"
	chosen, err = promptModel(bufio.NewReader(strings.NewReader("\n")), &out, ms)
	require.NoError(t, err)
	require.Equal(t, "sugar/conduit", chosen)
	ms[2].Catalog.Billing = "local"
	ms[2].Catalog.ToolsReported = true
	require.Contains(t, sugarModelItem(ms[2]).Detail, "Self-hosted")
	require.False(t, picker.Matches(sugarModelItem(ms[2]), "tools"))
	require.Equal(t, []provider.Model{ms[1]}, filterSetupModels(ms, "tools"))
}
