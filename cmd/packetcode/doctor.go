package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/packetcode/packetcode/internal/doctor"
)

func doctorBuilder() doctor.Builder {
	return doctor.Builder{
		ConfigProblems: configProblems, OfflineProviderProblems: offlineProviderProblems,
		DefaultModel:   providerDefaultModel,
		ModelOverrides: modelOverrides, UsesCustomProvider: usesCustomProvider,
		CodexAuthPath: codexAuthPath, OllamaHost: ollamaHost,
		HTTPServer: httpMCPServerConfig, MCPTimeoutSec: defaultMCPTimeoutSec,
	}
}

type doctorCheckFilter []string

func (f *doctorCheckFilter) String() string {
	if f == nil {
		return ""
	}
	return strings.Join(*f, ",")
}

func (f *doctorCheckFilter) Set(value string) error {
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			*f = append(*f, strings.ToLower(part))
		}
	}
	return nil
}

func runDoctorCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "emit machine-readable JSON")
	var filter doctorCheckFilter
	fs.Var(&filter, "check", "limit diagnostics to a section or check id; repeat or comma-separate")
	if err := parseCommandFlags(fs, args, stdout, stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "packetcode doctor: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	report := doctorBuilder().Build(version, commit)
	if filtered, err := doctor.Filter(report, filter); err != nil {
		fmt.Fprintf(stderr, "packetcode doctor: %v\n", err)
		return 2
	} else {
		report = filtered
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintf(stderr, "packetcode doctor: write json: %v\n", err)
			return 1
		}
	} else {
		renderDoctorReport(stdout, report)
	}
	if report.Status == doctor.Fail {
		return 1
	}
	return 0
}

func renderDoctorReport(w io.Writer, r doctor.Report) {
	fmt.Fprintln(w, "Packetcode Doctor")
	fmt.Fprintf(w, "version: %s (%s)\n", r.Version, r.Commit)
	fmt.Fprintf(w, "platform: %s\n", r.Platform)
	fmt.Fprintf(w, "cwd: %s\n", r.CWD)
	if r.EffectiveHome != "" {
		fmt.Fprintf(w, "home: %s (%s)\n", r.EffectiveHome, r.HomeSource)
	}
	fmt.Fprintf(
		w,
		"providers: %d configured, %d ready, %d warning, %d failed\n",
		r.ProviderSummary.Configured,
		r.ProviderSummary.Ready,
		r.ProviderSummary.Warning,
		r.ProviderSummary.Failed,
	)
	fmt.Fprintf(w, "status: %s\n", r.Status)

	current := ""
	for _, c := range r.Checks {
		if c.Section != current {
			current = c.Section
			fmt.Fprintf(w, "\n%s\n", current)
		}
		fmt.Fprintf(w, "  %-4s %s", strings.ToUpper(c.Status), c.Message)
		if c.Detail != "" {
			fmt.Fprintf(w, " - %s", c.Detail)
		}
		fmt.Fprintln(w)
		if c.Fix != "" {
			fmt.Fprintf(w, "       Fix: %s\n", c.Fix)
		}
	}
}
