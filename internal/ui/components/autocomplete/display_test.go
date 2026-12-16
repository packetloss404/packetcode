package autocomplete

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestCompletionPrefersLiteralExactMatch(t *testing.T) {
	m := New([]Entry{{Verb: "ModelPlus"}, {Verb: "Model"}, {Verb: "model"}, {Verb: "models"}})
	m.Open("/model")
	require.Equal(t, "model", m.SelectedVerb())
	m.Open("/Model")
	require.Equal(t, "Model", m.SelectedVerb())
	m.SetKind(KindFile)
	m.SetEntries([]Entry{{Verb: "a/main.go"}, {Verb: "main.go"}})
	m.Open("main.go")
	require.Equal(t, "main.go", m.SelectedVerb())
}

func TestCompletionBoundsAndSanitizesRows(t *testing.T) {
	m := New([]Entry{{Verb: "review", Usage: "/review [arguments]", Desc: "ok \x1b]52;c;danger\a\n" + strings.Repeat("界", 50)}})
	m.Open("/")
	for _, width := range []int{100, 56, 36, 20, 12, 3, 1} {
		m.SetWidth(width)
		view := m.View()
		require.NotContains(t, view, "\n")
		require.NotContains(t, view, "danger")
		require.LessOrEqual(t, ansi.StringWidth(view), width)
	}
}
