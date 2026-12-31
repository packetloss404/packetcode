package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/trial"
)

func runTrialCommand(args []string, stdout, stderr io.Writer) int {
	const usage = "usage: packetcode trial preview|run --base REV --candidate REV --test ./pkg::TestName [--guard ./pkg::TestGuard] [--fixture PATH] [--expect TEXT] [--timeout 90] [--confirm ID] [--json]"
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help") {
		fmt.Fprintln(stdout, usage)
		return 0
	}
	if len(args) == 0 || (args[0] != "preview" && args[0] != "run") {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	var opts trial.Options
	fs := flag.NewFlagSet("trial "+args[0], flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprintln(fs.Output(), usage); fs.PrintDefaults() }
	fs.StringVar(&opts.Base, "base", "", "baseline Git revision")
	fs.StringVar(&opts.Candidate, "candidate", "", "candidate Git revision")
	fs.StringVar(&opts.Test, "test", "", "named regression test")
	fs.Func("guard", "named test required to pass twice (repeatable)", func(s string) error { opts.Guards = append(opts.Guards, s); return nil })
	fs.Func("fixture", "identical repository-relative file (repeatable)", func(s string) error { opts.Fixtures = append(opts.Fixtures, s); return nil })
	fs.StringVar(&opts.Expect, "expect", "", "literal phrase required in baseline target output")
	fs.IntVar(&opts.Timeout, "timeout", 90, "seconds per checkout, 1 to 300")
	confirm := fs.String("confirm", "", "approve the exact preview ID for both runs and configured hooks")
	asJSON := fs.Bool("json", false, "include bounded command artifacts in a JSON run report")
	if err := parseCommandFlags(fs, args[1:], stdout, stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || opts.Base == "" || opts.Candidate == "" || opts.Test == "" ||
		(args[0] == "preview" && (*confirm != "" || *asJSON)) || (args[0] == "run" && *confirm == "") {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(stderr, "trial: cannot locate repository")
		return 1
	}
	home, err := config.ResolveHomeDir()
	if err != nil {
		fmt.Fprintln(stderr, "trial: cannot locate configuration")
		return 1
	}
	cfg, err := config.LoadFrom(filepath.Join(home, "config.toml"))
	if err != nil {
		fmt.Fprintln(stderr, "trial: cannot read configuration")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if args[0] == "preview" {
		err = trial.Preview(ctx, root, cfg, opts, stdout)
	} else {
		err = trial.Run(ctx, root, cfg, opts, *confirm, *asJSON, stdout)
	}
	if err != nil {
		fmt.Fprintln(stderr, "trial:", err)
		return 1
	}
	return 0
}
