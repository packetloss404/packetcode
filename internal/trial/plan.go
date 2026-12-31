package trial

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/sandbox"
)

type Options struct {
	Base, Candidate, Test string
	Guards, Fixtures      []string
	Expect                string
	Timeout               int
}

var (
	pkgPattern  = regexp.MustCompile(`^\.(?:/[A-Za-z0-9_][A-Za-z0-9_.-]*)*$`)
	namePattern = regexp.MustCompile(`^Test[A-Z0-9_][a-zA-Z0-9_]{0,159}$`)
)

type plan struct {
	opts                        Options
	root                        string
	base, candidate             snapshot
	pkg                         string
	tests                       []string
	args                        []string
	command                     string
	params                      json.RawMessage
	profile                     sandbox.Profile
	decision                    permissions.Result
	goPath, goVersion, goDigest string
	modCache                    string
	inputs                      []entry
	id                          string
}

func (p *plan) selectTests() error {
	pkg, _, _ := strings.Cut(p.opts.Test, "::")
	if len(pkg) > 256 || !pkgPattern.MatchString(pkg) || strings.Contains(pkg, "...") || len(p.opts.Guards) > 8 || len(p.opts.Fixtures) > 64 ||
		len(p.opts.Expect) > 512 || p.opts.Timeout < 1 || p.opts.Timeout > 300 {
		return errors.New("expected one local package, up to 8 guards, 64 fixtures, a short phrase and 1–300s timeout")
	}
	for _, spec := range append([]string{p.opts.Test}, p.opts.Guards...) {
		dir, name, ok := strings.Cut(spec, "::")
		if !ok || dir != pkg || !namePattern.MatchString(name) || slices.Contains(p.tests, name) {
			return errors.New("select distinct ./package::TestName tests from the same package")
		}
		p.tests = append(p.tests, name)
	}
	selector := "^(" + strings.Join(p.tests, "|") + ")$"
	p.args = []string{"test", "-json", "-count=1", "-run", selector, pkg}
	p.command = "go test -json -count=1 -run '" + selector + "' " + pkg
	p.params, _ = json.Marshal(map[string]any{"command": p.command, "cwd": ".", "timeout_sec": p.opts.Timeout})
	return nil
}

func (p *plan) authorize(cfg *config.Config) error {
	policy, err := permissions.FromConfig(cfg)
	if err != nil {
		return errors.New("invalid command permission settings")
	}
	p.decision = policy.Decide(permissions.Request{ToolName: "execute_command", RequiresApproval: true, Params: p.params})
	if p.decision.Decision != permissions.DecisionAllow && p.decision.Decision != permissions.DecisionAsk {
		return errors.New("execute_command denied by permission settings")
	}
	p.profile, err = sandbox.Parse(cfg.Sandbox.Profile)
	if err != nil || p.profile.Check() != nil {
		return errors.New("requested command sandbox unavailable")
	}
	return nil
}

func binaryDigest(name string) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", errors.New("cannot read Go executable")
	}
	defer f.Close()
	h := sha256.New()
	if n, err := io.Copy(h, io.LimitReader(f, 128<<20)); err != nil || n >= 128<<20 {
		return "", errors.New("cannot fingerprint Go executable")
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func (p *plan) toolchain() error {
	var err error
	p.goPath, err = exec.LookPath("go")
	if err != nil || !filepath.IsAbs(p.goPath) {
		return errors.New("need an installed local Go toolchain")
	}
	if p.profile.Enabled() {
		// The Linux runner exposes /usr/bin rather than the host's PATH.
		p.goPath = "/usr/bin/go"
	} else {
		p.modCache = os.Getenv("GOMODCACHE")
		if p.modCache == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return errors.New("cannot locate Go module cache")
			}
			p.modCache = filepath.Join(home, "go", "pkg", "mod")
		}
		if !filepath.IsAbs(p.modCache) {
			return errors.New("expected an absolute Go module cache path")
		}
	}
	info, err := buildinfo.ReadFile(p.goPath)
	if err != nil || info.Path != "cmd/go" {
		return errors.New("cannot identify installed Go toolchain")
	}
	p.goVersion = info.GoVersion
	p.goDigest, err = binaryDigest(p.goPath)
	return err
}

func prepare(ctx context.Context, root string, cfg *config.Config, opts Options) (*plan, error) {
	p := &plan{opts: opts, root: root}
	if err := p.selectTests(); err != nil {
		return nil, err
	}
	if err := p.authorize(cfg); err != nil {
		return nil, err
	}
	if err := p.toolchain(); err != nil {
		return nil, err
	}
	top, err := git(ctx, root, "", 8192, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, errors.New("start at a local Git repository root")
	}
	got, err := os.Stat(strings.TrimRight(string(top), "\r\n"))
	want, rootErr := os.Stat(root)
	if err != nil || rootErr != nil || !os.SameFile(got, want) {
		return nil, errors.New("start at the repository root")
	}
	p.base, err = readSnapshot(ctx, root, opts.Base)
	if err != nil {
		return nil, err
	}
	p.candidate, err = readSnapshot(ctx, root, opts.Candidate)
	if err != nil {
		return nil, err
	}
	if p.base.Commit == p.candidate.Commit {
		return nil, errors.New("select two different commits")
	}
	pkg := p.args[len(p.args)-1]
	p.pkg, p.inputs, err = p.base.inputs(ctx, root, pkg, opts.Fixtures)
	if err != nil {
		return nil, err
	}
	other, inputs, err := p.candidate.inputs(ctx, root, pkg, opts.Fixtures)
	if err != nil {
		return nil, err
	}
	if p.pkg != other || !slices.Equal(p.inputs, inputs) {
		return nil, errors.New("inconclusive: package, test sources or declared fixtures differ")
	}
	// Recompute every time. No editable plan file or ref is trusted on run.
	frozen, err := json.Marshal([]any{"trial-v1", p.root, p.base.Commit, p.candidate.Commit, p.pkg, p.inputs, opts, p.args, p.command, p.goPath, p.goDigest, p.modCache,
		runtime.GOOS, runtime.GOARCH, systemEnv(), fixedEnv, cfg.Permissions, cfg.Behavior.TrustMode, cfg.HookSettings(), p.profile})
	if err != nil {
		return nil, errors.New("cannot freeze preview")
	}
	p.id = fmt.Sprintf("%x", sha256.Sum256(frozen))
	return p, nil
}

func Preview(ctx context.Context, root string, cfg *config.Config, opts Options, out io.Writer) error {
	p, err := prepare(ctx, root, cfg, opts)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Base       %s\nCandidate  %s\nRun twice  %s\n", p.base.Commit, p.candidate.Commit, p.command)
	fmt.Fprintf(out, "%s %s/%s · %ds per side · policy %s · sandbox %s · module downloads off\n", p.goVersion, runtime.GOOS, runtime.GOARCH, opts.Timeout, p.decision.Decision, p.profile)
	fmt.Fprintf(out, "Go executable SHA256 %s\n", p.goDigest)
	fmt.Fprintf(out, "Matching test and fixture files · %d\nGuard tests · %d\n", len(p.inputs), len(opts.Guards))
	if opts.Expect != "" {
		fmt.Fprintln(out, "The baseline failure must contain the supplied phrase.")
	}
	fmt.Fprintf(out, "Runs code from both commits and configured hooks (%d pre, %d post). Only confirm trusted code. Detached snapshots alone provide no sandbox.\n", len(cfg.HookSettings().PreToolUse), len(cfg.HookSettings().PostToolUse))
	fmt.Fprintf(out, "Repeat these flags with trial run --confirm %s\n", p.id)
	return nil
}
