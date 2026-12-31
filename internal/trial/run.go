package trial

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/hooks"
	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/procrun"
	"github.com/packetcode/packetcode/internal/sandbox"
	"github.com/packetcode/packetcode/internal/tools"
)

var fixedEnv = []string{"GOENV=off", "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off", "GOMAXPROCS=4"}

// No shell for unsandboxed commands. The sandbox accepts only sh -c. Its
// command uses the fixed environment and strict package/name grammars.
func (p *plan) commandFor(dir, home string) (*exec.Cmd, error) {
	if p.profile.Enabled() {
		cmd := exec.Command("/bin/sh", "-c", "export "+strings.Join(fixedEnv, " ")+" && exec "+p.command)
		cmd.Dir = dir
		if err := p.profile.Wrap(cmd, dir); err != nil {
			return nil, errors.New("cannot apply requested sandbox")
		}
		return cmd, nil
	}
	cmd := exec.Command(p.goPath, p.args...)
	cmd.Dir = dir
	cmd.Env = append(systemEnv(), fixedEnv...)
	cmd.Env = append(cmd.Env, "GOMODCACHE="+p.modCache, "HOME="+home, "USERPROFILE="+home, "TMPDIR="+home, "TEMP="+home, "TMP="+home, "GOCACHE="+filepath.Join(home, "build"))
	return cmd, nil
}

func (p *plan) runSide(ctx context.Context, cfg *config.Config, s snapshot, seq int) (r result, stop bool) {
	r.Commit = s.Commit
	r.Exit = -1
	stop = true
	start := time.Now()
	defer func() { r.Elapsed = time.Since(start) }()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(p.opts.Timeout)*time.Second)
	defer cancel()
	tmp, err := os.MkdirTemp("", "packetcode-trial-")
	if err != nil {
		r.Issue = "cannot allocate checkout"
		return
	}
	defer func() {
		if os.RemoveAll(tmp) != nil {
			r.Issue = "temporary checkout cleanup failed"
			stop = true
		}
	}()
	dir, home := filepath.Join(tmp, "tree"), filepath.Join(tmp, "home")
	if os.Mkdir(dir, 0700) != nil || os.Mkdir(home, 0700) != nil {
		r.Issue = "cannot initialize checkout"
		return
	}
	original, err := s.checkout(ctx, p.root, dir)
	if err != nil {
		r.Issue = "cannot materialize pinned checkout"
		return
	}
	intact := func() bool {
		digest, err := treeDigest(ctx, dir)
		return err == nil && digest == original
	}
	filter := cfg.OutputFilter()
	runner := hooks.NewWithFilter(cfg.HookSettings(), dir, filter)
	payload := hooks.ToolPayload{ToolName: "execute_command", WorkingDir: dir, Arguments: p.params}
	if _, err := runner.RunPreToolUse(ctx, payload); err != nil {
		r.Issue = "PreToolUse blocked execution"
		return
	}
	digest, err := binaryDigest(p.goPath)
	if err != nil || digest != p.goDigest || !intact() {
		r.Issue = "toolchain or checkout changed"
		return
	}
	cmd, err := p.commandFor(dir, home)
	if err != nil {
		r.Issue = err.Error()
		return
	}
	defer sandbox.Release(cmd)
	stdout, stderr := procrun.NewBoundedBuffer(8<<20), procrun.NewBoundedBuffer(128<<10)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	var group procrun.Group
	if ctx.Err() != nil || group.Start(cmd) != nil {
		r.Issue = "could not start go test"
		return
	}
	interrupt := context.AfterFunc(ctx, func() { _, _ = group.Close() })
	waitErr := cmd.Wait()
	interrupt()
	outcome, closeErr := group.Close()
	if cmd.ProcessState != nil {
		r.Exit = cmd.ProcessState.ExitCode()
	}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		r.Issue = "cancelled or timed out"
	case closeErr != nil || outcome.Unconfirmed():
		r.Issue = "process cleanup unconfirmed"
	case waitErr != nil && !errors.As(waitErr, &exit):
		r.Issue = "command stream interrupted"
	case stdout.Truncated() || stderr.Truncated():
		r.Issue = "test stream exceeded capture limit"
	default:
		output, err := p.parse(&r, stdout.Bytes(), seq == 1)
		if err != nil {
			r.Issue = err.Error()
		}
		if stderr.String() != "" {
			output += "\n" + stderr.String()
		}
		res := tools.ToolResult{Content: output, IsError: r.Exit != 0 || r.Issue != "", Metadata: map[string]any{"exit_code": r.Exit, "commit": s.Commit}}
		r.Artifact = jobs.CommandArtifact(filter, seq, string(p.params), res)
		if !intact() {
			r.Issue = "checkout changed during tests"
			return
		}
		payload.Result = &hooks.ToolResult{Content: r.Artifact.Preview, IsError: res.IsError, Metadata: res.Metadata}
		_, _ = runner.RunPostToolUse(ctx, payload)
		if !intact() {
			r.Issue = "checkout changed during post-tool hooks"
			return
		}
		stop = false
	}
	return
}

func Run(ctx context.Context, root string, cfg *config.Config, opts Options, confirm string, asJSON bool, out io.Writer) error {
	p, err := prepare(ctx, root, cfg, opts)
	if err != nil {
		return err
	}
	if confirm != p.id {
		return errors.New("confirmation does not match current preview")
	}
	base, stop := p.runSide(ctx, cfg, p.base, 1)
	candidate := result{Commit: p.candidate.Commit, Exit: -1, Issue: "not run"}
	if !stop && ctx.Err() == nil {
		candidate, _ = p.runSide(ctx, cfg, p.candidate, 2)
	}
	if ctx.Err() != nil && candidate.Issue == "" {
		candidate.Issue = "trial interrupted"
	}
	if base.Issue == "" && candidate.Issue == "" && !maps.Equal(base.cases, candidate.cases) {
		candidate.Issue = "selected subtest names differ"
	}
	verdict := p.verdict(base, candidate)
	if asJSON {
		err = json.NewEncoder(out).Encode(map[string]any{"preview": p.id, "verdict": verdict, "base": base, "candidate": candidate})
		if err != nil {
			return errors.New("cannot write trial report")
		}
	} else {
		for _, r := range []result{base, candidate} {
			fmt.Fprintf(out, "%s · exit %d · %s %s\n", r.Commit, r.Exit, r.Elapsed.Round(time.Millisecond), r.Issue)
		}
		for _, name := range p.tests {
			fmt.Fprintf(out, "%s  %s → %s\n", name, display(base.Tests[name]), display(candidate.Tests[name]))
		}
		fmt.Fprintln(out, verdict)
	}
	if verdict != observedWithGuards && verdict != observedAlone {
		return errors.New("trial did not establish the requested transition")
	}
	return nil
}

func display(value string) string {
	if value == "" || value == "run" {
		return "unknown"
	}
	return value
}
