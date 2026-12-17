package app

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestTUIFixtureStatesRenderProductionComponents(t *testing.T) {
	wants := map[string]string{
		"user-assistant":  "context accounting",
		"thinking":        "Working",
		"streaming":       "failure occurs",
		"tool-running":    "Bash(go test",
		"tool-result":     "2 reads · 1 search",
		"approval":        "Allow exact command this session",
		"approval-tall":   "echo step 01",
		"error":           "timed out",
		"cancelled":       "turn cancelled",
		"queued":          "(queued)",
		"compacting":      "Compacting",
		"compacted":       "218000 -> 62400",
		"normal":          "manual mode on",
		"accept-edits":    "accept edits on",
		"auto":            "auto mode on",
		"plan":            "plan mode on",
		"bypass":          "bypass permissions on",
		"agents":          "packetcode agents",
		"workflows":       "packetcode workflows",
		"provider-picker": "Ctrl+A API key",
		"model-picker":    "gpt-5.6-sol",
	}
	if len(wants) != len(TUIFixtureStates) {
		t.Fatalf("fixture test covers %d states, registry has %d", len(wants), len(TUIFixtureStates))
	}
	for _, size := range []struct{ width, height int }{{72, 24}, {80, 24}, {100, 30}, {120, 40}} {
		for _, state := range TUIFixtureStates {
			name := fmt.Sprintf("%s/%dx%d", state, size.width, size.height)
			t.Run(name, func(t *testing.T) {
				model, err := NewTUIFixture(state)
				if err != nil {
					t.Fatal(err)
				}
				fixture := model.(*tuiFixtureModel)
				_, _ = fixture.Update(tea.WindowSizeMsg{Width: size.width, Height: size.height})
				view := fixture.View()
				if !strings.Contains(view, wants[state]) {
					t.Fatalf("fixture %q missing %q:\n%s", state, wants[state], view)
				}
				if state == "user-assistant" && !strings.Contains(view, "café · 中文 · 👩🏽‍💻") {
					t.Fatalf("fixture %q lost its complete Unicode cluster:\n%s", state, view)
				}
				if state == "approval-tall" {
					require.Equal(t, size.height, lipgloss.Height(view))
					require.Contains(t, view, "3. Reject")
					require.NotContains(t, view, "272K")
				} else if state != "workflows" && (!strings.Contains(view, "❯") || (state != "agents" && !strings.Contains(view, "272K"))) {
					t.Fatalf("fixture %q missing shared input/status chrome:\n%s", state, view)
				}
				for lineNo, line := range strings.Split(view, "\n") {
					if got := lipgloss.Width(line); got > size.width {
						t.Fatalf("fixture %q line %d is %d cells wide at %d columns:\n%s", state, lineNo+1, got, size.width, view)
					}
				}
			})
		}
	}
}

func TestTUIFixtureTallApproval(t *testing.T) {
	model, err := NewTUIFixture("approval-tall")
	require.NoError(t, err)
	update := func(msg tea.Msg) string {
		t.Helper()
		_, cmd := model.Update(msg)
		if cmd != nil {
			_, _ = model.Update(cmd())
		}
		return ansi.Strip(model.View())
	}
	update(tea.WindowSizeMsg{Width: 100, Height: 30})
	update(tea.KeyMsg{Type: tea.KeyDown})
	narrow := update(tea.WindowSizeMsg{Width: 22, Height: 8})
	require.Equal(t, 8, lipgloss.Height(narrow))
	require.Contains(t, narrow, "❯ 2. Session")
	require.Contains(t, narrow, "echo step 01")
	require.NotContains(t, narrow, "output 80")
	require.Contains(t, update(tea.KeyMsg{Type: tea.KeyPgDown}), "echo step 04")
	require.Contains(t, update(tea.KeyMsg{Type: tea.KeyEnd}), "session rules")
	require.Contains(t, update(tea.WindowSizeMsg{Width: 9, Height: 3}), "Resize")
	require.Contains(t, update(tea.KeyMsg{Type: tea.KeyEnter}), "Resize")
	update(tea.WindowSizeMsg{Width: 22, Height: 8})
	decision := update(tea.KeyMsg{Type: tea.KeyEnter})
	require.Contains(t, decision, "output 80")
	require.Contains(t, decision, "session selected")
	require.NotContains(t, decision, "3. Reject")
}

func TestTUIFixtureRejectsUnknownState(t *testing.T) {
	if _, err := NewTUIFixture("not-a-state"); err == nil {
		t.Fatal("expected unknown fixture error")
	}
}

func TestTUIFixtureResizeRecomposesStatusLineForTargetWidth(t *testing.T) {
	resizedModel, err := NewTUIFixture("user-assistant")
	if err != nil {
		t.Fatal(err)
	}
	resized := resizedModel.(*tuiFixtureModel)
	_, _ = resized.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	_, _ = resized.Update(tea.WindowSizeMsg{Width: 72, Height: 24})

	directModel, err := NewTUIFixture("user-assistant")
	if err != nil {
		t.Fatal(err)
	}
	direct := directModel.(*tuiFixtureModel)
	_, _ = direct.Update(tea.WindowSizeMsg{Width: 72, Height: 24})

	if got, want := resized.topbar.CustomLine(), direct.topbar.CustomLine(); got != want {
		t.Fatalf("resized status line retained wide layout\n got: %q\nwant: %q", got, want)
	}
}
