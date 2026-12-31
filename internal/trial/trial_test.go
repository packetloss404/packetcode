package trial

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
)

func fixtureRepo(t *testing.T) (string, Options, func(...string)) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("local Go toolchain required")
	}
	root := t.TempDir()
	gitDo := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		cmd.Env = append(systemEnv(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
			"GIT_AUTHOR_NAME=Trial", "GIT_AUTHOR_EMAIL=trial@example.invalid", "GIT_COMMITTER_NAME=Trial", "GIT_COMMITTER_EMAIL=trial@example.invalid")
		data, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", data)
	}
	gitDo("init", "-q")
	write := func(name, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(body), 0600))
	}
	write("go.mod", "module example.invalid/sample\n\ngo 1.24\n")
	write("fixture.txt", "same")
	write("sample.go", "package sample\nconst Value=false\n")
	write("sample_test.go", `package sample
import ("testing"; "os")
func TestRepair(t *testing.T){
if !Value{t.Fatal("bad selection","synthetic-sensitive-marker")}
}
func TestGuard(t *testing.T){
if _,err:=os.ReadFile("fixture.txt");err!=nil{t.Fatal("fixture")}
}
`)
	gitDo("add", ".")
	gitDo("commit", "-qm", "before")
	write("sample.go", "package sample\nconst Value=true\n")
	gitDo("commit", "-qam", "after")
	return root, Options{Base: "HEAD^", Candidate: "HEAD", Test: ".::TestRepair", Guards: []string{".::TestGuard"}, Fixtures: []string{"fixture.txt"}, Expect: "bad selection", Timeout: 90}, gitDo
}

func TestTrialObservedTransition(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles a local test module twice")
	}
	root, opts, _ := fixtureRepo(t)
	t.Setenv("PACKETCODE_API_KEY", "synthetic-sensitive-marker")
	cfg := config.Default()
	var out bytes.Buffer
	require.NoError(t, Preview(t.Context(), root, cfg, opts, &out))
	fields := strings.Fields(out.String())
	require.Contains(t, out.String(), "go test -json -count=1 -run '^(TestRepair|TestGuard)$' .")
	require.Contains(t, out.String(), "Matching test and fixture files · 2\nGuard tests · 1")
	require.Contains(t, out.String(), "must contain the supplied phrase")
	require.NotContains(t, out.String(), opts.Expect)
	id := fields[len(fields)-1]
	out.Reset()
	err := Run(t.Context(), root, cfg, opts, id, true, &out)
	require.NoError(t, err, "%s", out.String())
	require.NotContains(t, out.String(), "synthetic-sensitive-marker")
	var report struct {
		Base, Candidate result
		Verdict         string
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &report))
	require.Contains(t, report.Verdict, "Observed")
	require.Equal(t, "fail", report.Base.Tests["TestRepair"])
	require.Equal(t, "pass", report.Candidate.Tests["TestRepair"])
	require.Equal(t, "pass", report.Base.Tests["TestGuard"])
	require.Equal(t, "pass", report.Candidate.Tests["TestGuard"])
	require.Contains(t, report.Base.Artifact.Preview, "bad selection")
	require.Equal(t, 1, report.Base.Exit)
	require.Equal(t, 0, report.Candidate.Exit)
	require.NotEqual(t, report.Base.Commit, report.Candidate.Commit)
	require.Positive(t, report.Base.Elapsed)
}

func TestChangedInputsDeniedAndStale(t *testing.T) {
	root, opts, gitDo := fixtureRepo(t)
	cfg := config.Default()
	p, err := prepare(t.Context(), root, cfg, opts)
	require.NoError(t, err)
	changed := opts
	changed.Expect = "another"
	require.ErrorContains(t, Run(t.Context(), root, cfg, changed, p.id, false, &bytes.Buffer{}), "confirmation")
	cfg.Permissions.Profile = "safe"
	require.ErrorContains(t, Run(t.Context(), root, cfg, opts, p.id, false, &bytes.Buffer{}), "denied")
	cfg.Permissions.Profile = "full"
	cfg.Permissions.Tools = map[string]string{"execute_command": "deny"}
	require.ErrorContains(t, Run(t.Context(), root, cfg, opts, p.id, false, &bytes.Buffer{}), "denied")
	cfg = config.Default()
	cfg.Hooks.PreToolUse = []config.HookConfig{{Command: "exit 2"}}
	require.ErrorContains(t, Run(t.Context(), root, cfg, opts, p.id, false, &bytes.Buffer{}), "confirmation")
	q, err := prepare(t.Context(), root, cfg, opts)
	require.NoError(t, err)
	var out bytes.Buffer
	require.Error(t, Run(t.Context(), root, cfg, opts, q.id, false, &out))
	require.Contains(t, out.String(), "PreToolUse blocked")
	require.Contains(t, out.String(), "not run")
	if runtime.GOOS != "windows" {
		cfg.Hooks.PreToolUse[0].Command = "printf extra >> sample_test.go"
		p, err := prepare(t.Context(), root, cfg, opts)
		require.NoError(t, err)
		out.Reset()
		require.Error(t, Run(t.Context(), root, cfg, opts, p.id, false, &out))
		require.Contains(t, out.String(), "checkout changed")
	}
	for _, file := range []string{"fixture.txt", "sample_test.go"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, file), []byte("changed"), 0600))
		gitDo("commit", "-qam", "changed")
		_, err := prepare(t.Context(), root, cfg, opts)
		require.ErrorContains(t, err, "differ")
	}
}

func TestUnsafeSelections(t *testing.T) {
	for _, spec := range []string{"./..::TestA", "./x;id::TestA", "./...::TestA", "./x::TestA|TestB", "./x::TestA/sub", "./x::TestA'", "./$(x)::TestA", "./x::TestA$", "./x::TestA\n"} {
		require.Error(t, (&plan{opts: Options{Timeout: 30, Test: spec}}).selectTests(), spec)
	}
	for _, name := range []string{"../fixture", ".git/config", "x/../../x", "/file", "drive:file", "a\\b"} {
		require.False(t, regularPath(name))
	}
	p := &plan{opts: Options{Timeout: 30, Test: ".::TestA", Guards: []string{"./nested::TestB"}}}
	require.Error(t, p.selectTests())
}

func TestGroupCancellation(t *testing.T) {
	root, opts, gitDo := fixtureRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, "sample.go"), []byte("package sample\nimport \"time\"\nconst Value=true\nfunc init(){ time.Sleep(20*time.Second) }\n"), 0600))
	gitDo("commit", "-qam", "slow")
	cfg := config.Default()
	opts.Timeout = 1
	p, err := prepare(t.Context(), root, cfg, opts)
	require.NoError(t, err)
	started := time.Now()
	result, stop := p.runSide(t.Context(), cfg, p.candidate, 2)
	require.True(t, stop)
	require.NotEmpty(t, result.Issue)
	require.Less(t, time.Since(started), 10*time.Second)
}

func TestTrialRechecksEnabledPackHooks(t *testing.T) {
	root, opts, _ := fixtureRepo(t)
	home := t.TempDir()
	t.Setenv(config.HomeEnv, home)
	file := filepath.Join(home, "config.toml")
	cfg, err := config.LoadFrom(file)
	require.NoError(t, err)
	original, err := prepare(t.Context(), root, cfg, opts)
	require.NoError(t, err)
	data := []byte("schema_version=1\nname='checks'\n[[hooks.pre_tool_use]]\ncommand='exit 2'\nmatcher='execute_command'\n")
	pack, err := config.ParsePack(data)
	require.NoError(t, err)
	dir := filepath.Join(home, "packs")
	require.NoError(t, os.MkdirAll(dir, 0700))
	manifest, marker := config.PackPaths(dir, pack.Name)
	require.NoError(t, os.WriteFile(manifest, data, 0600))
	require.NoError(t, os.WriteFile(marker, []byte(pack.Activation(data)), 0600))
	cfg, err = config.LoadFrom(file)
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, Preview(t.Context(), root, cfg, opts, &out))
	require.Contains(t, out.String(), "1 pre, 0 post")
	require.ErrorContains(t, Run(t.Context(), root, cfg, opts, original.id, false, &out), "confirmation")
	next, err := prepare(t.Context(), root, cfg, opts)
	require.NoError(t, err)
	require.Error(t, Run(t.Context(), root, cfg, opts, next.id, false, &out))
	require.Contains(t, out.String(), "PreToolUse blocked")
}
