package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/packetcode/packetcode/internal/app"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/update"
)

func releaseClient() *update.Client {
	// Avoid loading workspace .env files or provider settings in the CLI.
	home, _ := config.HomeDir()
	return update.New(version, home)
}

func runUpdateCommand(args []string, stdout, stderr io.Writer) int {
	const usage = "usage: packetcode update [check|notes]"
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help") {
		fmt.Fprintln(stdout, usage)
		fmt.Fprintln(stdout, "Install the latest signed stable release. Use check or notes to inspect it without installing.")
		return 0
	}
	if len(args) > 1 || len(args) == 1 && args[0] != "check" && args[0] != "notes" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	return updateCommand(releaseClient(), args, stdout, stderr)
}

func updateCommand(c app.Updater, args []string, stdout, stderr io.Writer) int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	r, err := c.Check(ctx, false)
	if err != nil {
		fmt.Fprintln(stderr, "packetcode update:", err)
		return 1
	}
	fmt.Fprintln(stdout, c.Status(r))
	if len(args) > 0 {
		if args[0] == "notes" {
			fmt.Fprintln(stdout, r.Notes)
		}
		return 0
	}
	if !c.Newer(r.Tag) {
		return 0
	}
	if err = c.Install(ctx, r); err != nil {
		fmt.Fprintln(stderr, "packetcode update:", err)
		return 1
	}
	fmt.Fprintln(stdout, "Installed PacketCode", r.Tag, "· restart active sessions to use it")
	return 0
}

// Re-enter only after Bubble Tea has restored the terminal and the old
// runtime has closed its workers and MCP connections. No shell or prompt
// replay. The persisted chat selects its own provider and model.
func restartUpdated(r app.UpdateRestart, computer string) error {
	args := []string{"--resume", r.SessionID}
	if r.InPlace {
		args = append(args, "--in-place")
	}
	if computer != "" {
		args = append(args, "--computer", computer)
	}
	if r.Mode != "" {
		args = append(args, "--permission-mode", r.Mode)
	}
	if err := runReplacement(r.Path, args); err != nil {
		return fmt.Errorf("updated session exited (%w). Reopen with packetcode --resume %s", err, r.SessionID)
	}
	return nil
}
