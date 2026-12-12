package theme

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Highlight paints the selected-row background behind s, which may already
// contain styled segments, and pads every line to width columns (or to the
// widest line when width <= 0).
//
// Wrapping styled text in lipgloss.NewStyle().Background(...).Render does not
// work: each segment ends with a full SGR reset, which also clears the outer
// background, so only the unstyled stretches were highlighted. Re-applying the
// background after every reset keeps the bar continuous.
func Highlight(s string, width int) string {
	bg := backgroundSeq(BaseSurfaceBright)
	lines := strings.Split(s, "\n")
	if width <= 0 {
		for _, l := range lines {
			width = max(width, ansi.StringWidth(l))
		}
	}
	for i, l := range lines {
		if pad := width - ansi.StringWidth(l); pad > 0 {
			l += strings.Repeat(" ", pad)
		}
		if bg != "" {
			l = strings.ReplaceAll(l, "\x1b[0m", "\x1b[0m"+bg)
			l = strings.ReplaceAll(l, "\x1b[m", "\x1b[m"+bg)
			l = bg + l + "\x1b[0m"
		}
		lines[i] = l
	}
	return strings.Join(lines, "\n")
}

// backgroundSeq returns the escape sequence that sets c as the background in
// the active color profile, or "" when the profile renders no color.
func backgroundSeq(c lipgloss.TerminalColor) string {
	const probe = "x"
	out := lipgloss.NewStyle().Background(c).Render(probe)
	if i := strings.Index(out, probe); i > 0 {
		return out[:i]
	}
	return ""
}
