// Package welcome renders the initial splash screen with a centered
// PacketCode wordmark, version label, and prompt help.
package welcome

import (
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/packetcode/packetcode/internal/ui/theme"
)

const art = `██████╗  █████╗  ██████╗██╗  ██╗███████╗████████╗ ██████╗ ██████╗ ██████╗ ███████╗
██╔══██╗██╔══██╗██╔════╝██║ ██╔╝██╔════╝╚══██╔══╝██╔════╝██╔═══██╗██╔══██╗██╔════╝
██████╔╝███████║██║     █████╔╝ █████╗     ██║   ██║     ██║   ██║██║  ██║█████╗
██╔═══╝ ██╔══██║██║     ██╔═██╗ ██╔══╝     ██║   ██║     ██║   ██║██║  ██║██╔══╝
██║     ██║  ██║╚██████╗██║  ██╗███████╗   ██║   ╚██████╗╚██████╔╝██████╔╝███████╗
╚═╝     ╚═╝  ╚═╝ ╚═════╝╚═╝  ╚═╝╚══════╝   ╚═╝    ╚═════╝ ╚═════╝ ╚═════╝ ╚══════╝`

const name = "packetcode"
const help = "type a message below to begin · / for commands"

// Render returns the centred welcome screen for a viewport of the given
// width and height. The version string is shown beneath the wordmark.
func Render(width, height int, version string) string {
	if width <= 0 || height <= 0 {
		return ""
	}

	return lipgloss.Place(width, height, lipgloss.Left, lipgloss.Center, content(width, height, version))
}

// RenderInline fits the welcome splash above the live composer, adding
// breathing room when there are spare rows.
func RenderInline(width, height int, version string) string {
	body := content(width, height, version)
	if body == "" {
		return ""
	}
	spare := height - lipgloss.Height(body)
	above := min(3, spare)
	below := min(2, spare-above)
	return strings.Repeat("\n", above) + body + strings.Repeat("\n", below)
}

func content(width, height int, version string) string {
	if width < len(name) || height < 1 {
		return ""
	}
	accent := lipgloss.NewStyle().Foreground(theme.AccentPrimary)
	wordmark := accent.Bold(true).Render(name)
	// Reserve one cell on each side of the large wordmark, plus room for its labels.
	if width >= lipgloss.Width(art)+2 && height >= lipgloss.Height(art)+4 {
		wordmark = accent.Render(art)
	}
	body := centerBlock(width, wordmark)
	if height >= lipgloss.Height(wordmark)+2 && version != "" && !strings.ContainsAny(version, "\r\n") && lipgloss.Width(version) <= width {
		body += "\n\n" + centerBlock(width, theme.StyleDim.Render(version))
	}
	if height >= lipgloss.Height(body)+2 && lipgloss.Width(help) <= width {
		body += "\n\n" + centerBlock(width, theme.StyleSecondary.Render(help))
	}
	return body
}

// Center a whole block with a shared left edge so uneven rows of the
// wordmark keep their alignment. Trailing cells are left to the renderer.
func centerBlock(width int, block string) string {
	left := strings.Repeat(" ", (width-lipgloss.Width(block))/2)
	return left + strings.ReplaceAll(block, "\n", "\n"+left)
}
