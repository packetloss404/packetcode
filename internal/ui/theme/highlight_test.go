package theme

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func withTrueColor(t *testing.T) {
	t.Helper()
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
}

// The selected-row bar used to vanish after the first styled segment, because
// each segment's reset also cleared the outer background. Every reset inside
// a highlighted line must now be followed by the background again.
func TestHighlightSurvivesInnerResets(t *testing.T) {
	withTrueColor(t)
	bg := backgroundSeq(BaseSurfaceBright)
	if bg == "" {
		t.Fatal("no background sequence under a true-color profile")
	}
	row := "▶ " + StyleSuccess.Render("✓") + " " + StyleAccent.Render("44b75594") + "  " + StylePrimary.Render("prompt") +
		"\n" + StyleDim.Render("    details")
	out := Highlight(row, 40)

	for n, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, bg) {
			t.Errorf("line %d does not start with the background: %q", n, line)
		}
		if got := ansi.StringWidth(line); got != 40 {
			t.Errorf("line %d width = %d, want 40", n, got)
		}
		body := strings.TrimSuffix(line, "\x1b[0m")
		for i := strings.Index(body, "\x1b[0m"); i >= 0; {
			rest := body[i+len("\x1b[0m"):]
			if !strings.HasPrefix(rest, bg) {
				t.Errorf("line %d: reset at byte %d is not followed by the background: %q", n, i, line)
			}
			next := strings.Index(rest, "\x1b[0m")
			if next < 0 {
				break
			}
			i += len("\x1b[0m") + next
		}
	}
}

func TestHighlightWithoutColorOnlyPads(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.Ascii)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	if got := Highlight("ab\nabcd", 0); got != "ab  \nabcd" {
		t.Fatalf("Highlight = %q", got)
	}
}
