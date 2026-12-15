package main

import (
	"fmt"
	"os"
	"runtime"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/term"
	"github.com/muesli/termenv"
)

func isWindowsConsole(out *os.File) bool {
	return runtime.GOOS == "windows" && term.IsTerminal(out.Fd())
}

func configureTUIColor(mode string, windowsConsole bool) error {
	switch mode {
	case "auto":
		if windowsConsole {
			// Use the console's native color depth even when the shell
			// inherited CI, NO_COLOR or CLICOLOR=0. --color=never opts out.
			out := termenv.NewOutput(os.Stdout, termenv.WithTTY(true))
			lipgloss.SetColorProfile(out.ColorProfile())
		}
	case "always":
		lipgloss.SetColorProfile(termenv.TrueColor)
	case "never":
		lipgloss.SetColorProfile(termenv.Ascii)
	default:
		return fmt.Errorf("invalid --color %q (use auto, always, or never)", mode)
	}
	return nil
}
