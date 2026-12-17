package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestApp_ModelPickerFitsAboveMultilineDraft(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	a.resize(72, 24)
	a.input.SetMaxRows(10)
	draft := strings.Repeat("draft line\n", 9) + "final line"
	a.input.SetValue(draft)
	r.prov.models = append(r.prov.models, provider.Model{ID: "third"}, provider.Model{ID: "fourth"}, provider.Model{ID: "fifth"})
	resolveCmd(t, a, routeKey(t, a, "alt+m"))
	a.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	view := a.View()
	require.LessOrEqual(t, lipgloss.Height(view), 24)
	require.Contains(t, view, "This session only")
	require.Contains(t, view, "fake-model")
	routeKey(t, a, "esc")
	require.Equal(t, draft, a.input.Value())
}

func TestApp_ModelPickerLoadsBehindApproval(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	load := routeKey(t, a, "alt+m")
	if load == nil || !a.picker.Loading() {
		t.Fatal("expected a pending model discovery")
	}
	showApprovalForTest(a)
	resolveCmd(t, a, load)
	a.Update(tea.KeyMsg{Type: tea.KeyDown})
	if !a.approval.Visible() || a.picker.Loading() || a.picker.CursorID() != "fake-model" {
		t.Fatal("picker must finish loading while approval retains the keyboard")
	}

	resolveCmd(t, a, routeKey(t, a, "esc"))
	if a.approval.Visible() || !a.picker.Visible() {
		t.Fatal("dismissing approval should reveal the picker")
	}
	a.Update(tea.KeyMsg{Type: tea.KeyDown})
	if got := a.picker.CursorID(); got != "fake-mini" {
		t.Fatalf("after dismissal, down selected %q, want fake-mini", got)
	}

	r.prov.models = append(r.prov.models, provider.Model{ID: "new-after-approval"})
	_, refresh := a.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	resolveCmd(t, a, refresh)
	if a.picker.Refreshing() || !strings.Contains(a.picker.View(), "new-after-approval") {
		t.Fatal("Ctrl+R did not refresh the picker after dismissal")
	}
}
