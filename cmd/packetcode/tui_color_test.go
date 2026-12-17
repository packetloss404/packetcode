package main

import (
	"flag"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/packetcode/packetcode/internal/ui/components/input"
	"github.com/packetcode/packetcode/internal/ui/components/welcome"
)

func TestTUIColor(t *testing.T) {
	prev := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	flags := registerFlags(flag.NewFlagSet("packetcode", flag.ContinueOnError))
	t.Setenv("CI", "1")
	// Simulate a truecolor console on the Unix test runners too.
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("COLORTERM", "truecolor")
	t.Setenv("CLICOLOR_FORCE", "")
	for _, tc := range []struct {
		name, mode, noColor, cliColor string
		wantColor                     bool
	}{
		{"interactive console with CI", *flags.color, "", "", true},
		{"inherited NO_COLOR", *flags.color, "1", "", true},
		{"inherited CLICOLOR", *flags.color, "", "0", true},
		{"explicit override", "always", "1", "0", true},
		{"explicit plain text", "never", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NO_COLOR", tc.noColor)
			t.Setenv("CLICOLOR", tc.cliColor)
			if tc.wantColor {
				lipgloss.SetColorProfile(termenv.Ascii)
			} else {
				lipgloss.SetColorProfile(termenv.TrueColor)
			}
			if err := configureTUIColor(tc.mode, true); err != nil {
				t.Fatal(err)
			}
			prompt := input.New()
			prompt.Resize(100, 30)
			for name, view := range map[string]string{
				"logo":   welcome.RenderInline(100, 24, "test"),
				"prompt": prompt.View(),
			} {
				if tc.wantColor && !strings.Contains(view, "38;2;0;217;255m") {
					t.Errorf("%s missing cyan accent: %q", name, view)
				}
				if !tc.wantColor && strings.Contains(view, "\x1b[") {
					t.Errorf("%s contains unexpected styling: %q", name, view)
				}
			}
		})
	}
}

func TestPipeIsNotWindowsConsole(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if isWindowsConsole(w) {
		t.Fatal("redirected output detected as a Windows console")
	}
	prev := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	lipgloss.SetColorProfile(termenv.Ascii)
	if err := configureTUIColor("auto", isWindowsConsole(w)); err != nil {
		t.Fatal(err)
	}
	if lipgloss.ColorProfile() != termenv.Ascii {
		t.Fatal("auto enabled color for redirected output")
	}
}
