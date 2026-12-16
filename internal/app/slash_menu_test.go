package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

func TestSlashEscapeDoesNotAcceptCompletion(t *testing.T) {
	for _, text := range []string{"//model", "//provider", "//help", "//"} {
		t.Run(text, func(t *testing.T) {
			a := newTestApp(t).app
			typeRunes(t, a, text)
			require.False(t, a.autocomplete.Visible())
			cmd := sendKey(t, a, tea.KeyEnter)
			require.NotNil(t, cmd)
			a.streaming = true
			a.updateInner(cmd().(input.SubmitMsg))
			require.False(t, a.picker.Visible())
			require.Len(t, a.queuedInputs, 1)
			require.Equal(t, text[1:], a.queuedInputs[0].Text)
		})
	}
}

func TestSlashMenuKeyboardOwnership(t *testing.T) {
	a := newTestApp(t).app
	typeRunes(t, a, "/zzzz")
	require.Empty(t, a.autocomplete.View())
	sendKey(t, a, tea.KeyCtrlJ)
	require.Equal(t, "/zzzz\n", a.input.Value())
	a.input.Reset()
	a.resize(96, 32)
	a.spinner.Start("Working…")
	typeRunes(t, a, "/hel")
	require.Contains(t, a.View(), "/help")
	sendKey(t, a, tea.KeyDown)
	selected := a.autocomplete.SelectedVerb()
	a.updateInner(struct{}{})
	require.Equal(t, selected, a.autocomplete.SelectedVerb())
	sendKey(t, a, tea.KeyEsc)
	a.updateInner(struct{}{})
	require.False(t, a.autocomplete.Visible())
}

func TestSlashMenuSelectionSurvivesBackgroundUpdates(t *testing.T) {
	a := newTestApp(t).app
	typeRunes(t, a, "/c")
	sendKey(t, a, tea.KeyDown)
	require.Equal(t, "clear", a.autocomplete.SelectedVerb())
	a.updateInner(struct{}{})
	sendKey(t, a, tea.KeyEnter)
	require.Equal(t, "/clear ", a.input.Value())
}

func TestSlashMenuLiteralRunesAreNotActions(t *testing.T) {
	for _, word := range []string{"enter", "tab", "down", "ctrl+j", "esc"} {
		t.Run(word, func(t *testing.T) {
			a := newTestApp(t).app
			typeRunes(t, a, "/")
			a.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(word)})
			require.Equal(t, "/"+word, a.input.Value())
		})
	}
}

func TestSlashVerbMustTouchSlash(t *testing.T) {
	for _, text := range []string{"/ quit", "/\nexit", "/\tclear", "/\u00a0trust on"} {
		_, _, ok := ParseSlashCommand(text)
		require.False(t, ok, text)
	}
}

func TestSlashCommandDirectoryWithLiteralBrackets(t *testing.T) {
	t.Setenv("PACKETCODE_HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "project[2]")
	dir := filepath.Join(root, ".packetcode", "commands")
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lint.md"), []byte("Check code."), 0600))
	reg := LoadSlashRegistry(root, nil)
	cmd, ok := reg.Lookup("lint")
	require.True(t, ok)
	require.Equal(t, "Check code.", cmd.Body)
}

func TestSlashMenuHiddenAliasIsNotRewritten(t *testing.T) {
	a := newTestApp(t).app
	typeRunes(t, a, "/workflow")
	require.False(t, a.autocomplete.Visible())
	cmd := sendKey(t, a, tea.KeyEnter)
	require.NotNil(t, cmd)
	require.Equal(t, input.SubmitMsg{Text: "/workflow"}, cmd())
}

func TestSlashMenuInvalidQuitDoesNotExit(t *testing.T) {
	for _, name := range []string{"exit", "quit"} {
		a := newTestApp(t).app
		_, cmd := a.updateInner(input.SubmitMsg{Text: "/" + name + " extra"})
		require.Nil(t, cmd)
		convContains(t, a, "usage: /"+name)
		_, cmd = a.updateInner(input.SubmitMsg{Text: "/" + name})
		require.NotNil(t, cmd)
		require.IsType(t, tea.QuitMsg{}, cmd())
	}
}

func TestSlashMenuInvalidActionDoesNotRun(t *testing.T) {
	r := newTestApp(t)
	mgr := wireJobsManagerForSlashTest(t, r)
	t.Cleanup(func() { _ = mgr.Shutdown(testwait.Timeout(2 * time.Second)) })
	for _, text := range []string{"/clear extra", "/undo extra", "/cancel all extra", "/cancel job extra"} {
		_, cmd := r.app.updateInner(input.SubmitMsg{Text: text})
		require.Nil(t, cmd)
		convContains(t, r.app, "usage: "+strings.Fields(text)[0])
	}
}

func TestSlashMenuSpawnRejectsMistypedFlags(t *testing.T) {
	for _, args := range [][]string{{"--model-id", "id", "work"}, {"--provider", "--write", "work"}, {"--model", "--provider", "qa", "work"}, {"--computer", "--model", "m", "work"}, {"--write", "--unknown"}} {
		_, err := ParseSpawnOptions(args)
		require.Error(t, err, "%v", args)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--", "--model", "id"}, "--model id"},
		{[]string{"--write", "--", "--long-option"}, "--long-option"},
		{[]string{"fix", "--provider", "flag"}, "fix --provider flag"},
		{[]string{"-", "review"}, "- review"},
		{[]string{"---", "review"}, "--- review"},
		{[]string{"--check syntax in this freeform agent draft"}, "--check syntax in this freeform agent draft"},
	} {
		opts, err := ParseSpawnOptions(tc.args)
		require.NoError(t, err)
		require.Equal(t, tc.want, opts.Prompt)
	}
}
