package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/app"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

// restartUpdated replaces the process on Unix. Route only the replacement
// child back into the offline harness before Go parses its own test flags.
func TestMain(m *testing.M) {
	if addr := os.Getenv("PACKETCODE_TEST_UPDATE_RESUME"); addr != "" && len(os.Args) > 1 && os.Args[1] == "--resume" {
		os.Args = append([]string{os.Args[0], "-test.run=^TestOfflineInteractiveE2E$", "--",
			"offline-interactive", "resumed", addr}, os.Args[1:]...)
	}
	os.Exit(m.Run())
}

// Each launch builds the complete interactive runtime in a fresh process.
// Only the terminal is replaced: the wizard still reads stdin, Bubble Tea
// runs the app, and the configured MCP server talks stdio to a third process.
func TestOfflineInteractiveE2E(t *testing.T) {
	if args := flag.Args(); len(args) >= 3 && args[0] == "offline-interactive" {
		if args[1] == "update" {
			require.Len(t, args, 4)
			exe, err := os.Executable()
			require.NoError(t, err)
			t.Setenv("PACKETCODE_TEST_UPDATE_RESUME", args[2])
			require.NoError(t, restartUpdated(app.UpdateRestart{
				Path: exe, SessionID: args[3], Mode: "read_only", InPlace: true,
			}, ""))
			return
		}
		runOfflineLaunch(t, args[1], args[2], args[3:])
		return
	}

	project, home := t.TempDir(), t.TempDir()
	exe, err := os.Executable()
	require.NoError(t, err)
	var requests atomic.Int32
	server := httptest.NewServer(offlineProvider(t, &requests))
	defer server.Close()

	// No default provider or model. The first launch must take the setup
	// path. The second credential is deliberately only in the child env.
	cfg := config.Default()
	cfg.Providers["zulu"] = config.ProviderConfig{
		Type: "openai_compatible", BaseURL: server.URL + "/zulu",
	}
	cfg.Providers["beta"] = config.ProviderConfig{
		Type: "openai_compatible", BaseURL: server.URL + "/beta",
		APIKeyEnv: "TEST_BETA_KEY", DefaultModel: "editor",
	}
	cfg.MCP["fixture"] = config.MCPServerConfig{
		Command: exe, Args: []string{"-test.run=^TestMCPSchemaFixture$"},
		Env: map[string]string{"PACKETCODE_SCHEMA_FIXTURE": "1", "GORACE": "atexit_sleep_ms=0"},
	}
	path := filepath.Join(home, "config.toml")
	require.NoError(t, cfg.SaveTo(path))
	workflows := filepath.Join(project, ".packetcode", "workflows")
	require.NoError(t, os.MkdirAll(workflows, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(workflows, "audit.toml"), []byte(`
schema_version = 1
name = "audit"
[inputs]
target = "default"
[[phases]]
name = "inspect"
[[phases.steps]]
name = "check"
mode = "single"
bind = "findings"
prompt = "Inspect {{.inputs.target}}"
[[phases]]
name = "report"
[[phases.steps]]
name = "summarize"
mode = "single"
prompt = "Summarize {{.steps.findings}}"
`), 0o600))

	launch := func(phase string, extra ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), testwait.Timeout(5*time.Second))
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestOfflineInteractiveE2E$", "--",
			"offline-interactive", phase, server.Listener.Addr().String())
		cmd.Args = append(cmd.Args, extra...)
		cmd.Dir = project
		cmd.Env = []string{
			"HOME=" + home, "USERPROFILE=" + home, "PACKETCODE_HOME=" + home,
			"TEST_BETA_KEY=beta-fixture", "GORACE=atexit_sleep_ms=0", "NO_COLOR=1",
			"GIT_CEILING_DIRECTORIES=" + filepath.Dir(project), "GIT_CONFIG_NOSYSTEM=1",
		}
		for _, k := range []string{"PATH", "SYSTEMROOT", "COMSPEC", "PATHEXT", "TEMP", "TMP", "TMPDIR", testwait.ScaleEnv} {
			if v, ok := os.LookupEnv(k); ok {
				cmd.Env = append(cmd.Env, k+"="+v)
			}
		}
		if phase == "setup" {
			// Custom slugs follow the built-ins in alphabetical order.
			choice := len(providerFactoriesFromConfig(cfg))
			cmd.Stdin = strings.NewReader(fmt.Sprintf("%d\nzulu-fixture\nreader\n", choice))
		}
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s launch:\n%s", phase, out)
		require.NotContains(t, string(out), "zulu-fixture")
		require.NotContains(t, string(out), "beta-fixture")
		return string(out)
	}

	require.Contains(t, launch("setup"), "Saved. Active: zulu / reader")
	var saved config.Config
	_, err = toml.DecodeFile(path, &saved)
	require.NoError(t, err)
	require.Equal(t, config.DefaultConfig{Provider: "beta", Model: "editor"}, saved.Default)
	require.Equal(t, "reader", saved.Providers["zulu"].DefaultModel)
	require.Equal(t, "zulu-fixture", saved.Providers["zulu"].APIKey)
	require.Empty(t, saved.Providers["beta"].APIKey)

	chat := func() *session.Session {
		t.Helper()
		sm := session.NewManager(filepath.Join(home, "sessions"))
		history, problems, err := sm.ListWorkspace(session.Workspace{WorkingDir: project}, false)
		require.NoError(t, err)
		require.Empty(t, problems)
		require.Len(t, history, 1)
		s, err := sm.ReadSnapshot(history[0].ID)
		require.NoError(t, err)
		require.Equal(t, "beta", s.Provider)
		require.Equal(t, "editor", s.Model)
		require.Equal(t, session.MCPPolicy{Only: true, Names: []string{"fixture__small"}, Budget: 60}, s.MCPPolicy)
		return s
	}
	before := chat()
	require.NotEmpty(t, before.Messages)
	require.Contains(t, before.Messages[len(before.Messages)-1].Content, "worker finding")
	require.Equal(t, 120, before.TokenUsage.TotalInput, "only the six foreground requests belong to the chat")
	require.Equal(t, int32(9), requests.Load())

	require.Contains(t, launch("update", before.ID), "resumed after update "+before.ID)
	resumed := chat()
	require.Equal(t, before.ID, resumed.ID)
	require.Equal(t, before.Messages, resumed.Messages)
	require.Equal(t, before.TokenUsage, resumed.TokenUsage)
	require.Equal(t, int32(9), requests.Load(), "updater restart must not replay a prompt")

	require.NotContains(t, launch("continue"), "Welcome to packetcode")
	after := chat()
	require.Equal(t, before.ID, after.ID)
	require.Len(t, after.Messages, len(before.Messages)+4)
	require.Equal(t, before.Messages, after.Messages[:len(before.Messages)])
	require.Equal(t, "refusal recorded", after.Messages[len(after.Messages)-1].Content)
	require.Equal(t, before.TokenUsage.TotalInput+40, after.TokenUsage.TotalInput)
	require.Equal(t, int32(11), requests.Load(), "restart must not replay jobs or tool calls")
	for _, name := range []string{"approved.txt", "remembered.txt"} {
		data, err := os.ReadFile(filepath.Join(project, name))
		require.NoError(t, err)
		require.Equal(t, "approved content", string(data))
	}
	require.NoFileExists(t, filepath.Join(project, "rejected.txt"))
}

// Run the real Bubble Tea event loop without touching the host terminal.
// Wait for a rendered condition before sending input. A reply leaving the
// live region indicates the turn was committed to native scrollback.
type offlineUI struct {
	*app.App
	steps []offlineStep
}

type offlineStep struct {
	visible []string
	row     *regexp.Regexp
	gone    string
	send    []tea.Msg
}

func (m *offlineUI) Init() tea.Cmd {
	return tea.Batch(m.App.Init(), func() tea.Msg { return tea.WindowSizeMsg{Width: 140, Height: 45} })
}

func (m *offlineUI) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, cmd := m.App.Update(msg)
	if len(m.steps) == 0 {
		return m, cmd
	}
	frame := ansi.Strip(m.View())
	next := m.steps[0]
	for _, text := range next.visible {
		if !strings.Contains(frame, text) {
			return m, cmd
		}
	}
	if next.gone != "" && strings.Contains(frame, next.gone) {
		return m, cmd
	}
	if next.row != nil && !next.row.MatchString(frame) {
		return m, cmd
	}
	m.steps = m.steps[1:]
	if len(m.steps) == 0 {
		return m, tea.Quit
	}
	var actions []tea.Cmd
	for _, action := range next.send {
		actions = append(actions, func() tea.Msg { return action })
	}
	return m, tea.Batch(cmd, tea.Sequence(actions...))
}

func runOfflineLaunch(t *testing.T, phase, addr string, args []string) {
	// Even a regression in wizard ordering or provider routing must not
	// send a synthetic request outside this fixture.
	host, _, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	require.True(t, net.ParseIP(host).IsLoopback())
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, target string) (net.Conn, error) {
		if target != addr {
			return nil, fmt.Errorf("unexpected destination %q", target)
		}
		return (&net.Dialer{}).DialContext(ctx, network, target)
	}
	http.DefaultTransport = transport

	submit := func(text string) tea.Msg { return input.SubmitMsg{Text: text} }
	key := func(r rune) tea.Msg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }
	esc := tea.KeyMsg{Type: tea.KeyEsc}
	steps := []offlineStep{
		{visible: []string{"reader"}, send: []tea.Msg{
			submit("/mcp select fixture__small"), submit("/mcp budget 60"), submit("Consult the fixture"),
		}},
		{visible: []string{"Allow once", "fixture__small"}, send: []tea.Msg{key('1')}},
		{visible: []string{"fixture confirmed"}},
		{gone: "fixture confirmed", send: []tea.Msg{submit("/provider beta"), submit("Write approved.txt")}},
		{visible: []string{"Allow once", "approved.txt"}, send: []tea.Msg{key('2')}},
		{visible: []string{"approval recorded"}},
		{gone: "approval recorded", send: []tea.Msg{submit("Write remembered.txt")}},
		{visible: []string{"grant reused"}},
		{gone: "grant reused", send: []tea.Msg{submit("/spawn Inspect project"), submit("/agents")}},
		{visible: []string{"1 completed"}, send: []tea.Msg{key('i')}},
		{visible: []string{"injected"}, send: []tea.Msg{esc, submit("/workflows run audit target=approved.txt")}},
		// Only a terminal run header is sufficient. Individual job rows
		// can already say "completed" during the next phase.
		{row: regexp.MustCompile(`audit .*completed`), visible: []string{"workflow report"}},
	}
	if phase == "continue" {
		steps = []offlineStep{
			{visible: []string{"editor"}, send: []tea.Msg{submit("/workflows")}},
			{visible: []string{"0 runs"}, send: []tea.Msg{esc, submit("/agents")}},
			{visible: []string{"3 completed", "injected", "worker finding", "audit finding", "workflow report"},
				send: []tea.Msg{esc, submit("Write rejected.txt")}},
			{visible: []string{"Allow once", "rejected.txt"}, send: []tea.Msg{key('3')}},
			{visible: []string{"refusal recorded"}},
			{gone: "refusal recorded"},
		}
	}
	resume, mode, inPlace := "", "ask", true
	if phase == "resumed" {
		fs := flag.NewFlagSet("packetcode", flag.ContinueOnError)
		f := registerFlags(fs)
		require.NoError(t, fs.Parse(args))
		require.Empty(t, fs.Args(), "a restart must not forward a prompt")
		require.False(t, *f.trust)
		require.True(t, *f.inPlace)
		require.NotEmpty(t, *f.resume)
		resume, mode, inPlace = *f.resume, *f.permissionMode, *f.inPlace
		steps = []offlineStep{{visible: []string{"beta·editor", "read-only mode on"}}}
	}
	err = runWithUI("", "", resume, phase == "continue", false, mode, "", terminalOptions{inPlace: inPlace}, func(a *app.App) error {
		m := &offlineUI{App: a, steps: steps}
		ctx, cancel := context.WithTimeout(t.Context(), testwait.Timeout(2*time.Second))
		defer cancel()
		p := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutRenderer(), tea.WithContext(ctx))
		a.SetSendFunc(p.Send)
		_, err := p.Run()
		if len(m.steps) != 0 {
			return fmt.Errorf("stopped at step %d (%+v): %v\n%s", len(steps)-len(m.steps)+1, m.steps[0], err, ansi.Strip(a.View()))
		}
		return err
	})
	require.NoError(t, err)
	if phase == "resumed" {
		fmt.Println("resumed after update", resume)
	}
}

func offlineProvider(t *testing.T, requests *atomic.Int32) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/zulu/models" {
			if r.Header.Get("Authorization") != "Bearer zulu-fixture" {
				t.Error("wizard did not validate the entered key")
			}
			fmt.Fprint(w, `{"data":[{"id":"other"},{"id":"reader"}]}`)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/beta/models" {
			if r.Header.Get("Authorization") != "Bearer beta-fixture" {
				t.Error("beta model lookup did not use the configured environment key")
			}
			fmt.Fprint(w, `{"data":[{"id":"editor"}]}`)
			return
		}
		var req struct {
			runWireRequest
			Tools []struct{ Function struct{ Name string } }
		}
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) == 0 {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		n := requests.Add(1)
		slug, model := "beta", "editor"
		if n <= 2 {
			slug, model = "zulu", "reader"
		}
		if r.URL.Path != "/"+slug+"/chat/completions" || r.Header.Get("Authorization") != "Bearer "+slug+"-fixture" || req.Model != model {
			t.Errorf("request %d: wrong route or credentials, path=%q model=%q", n, r.URL.Path, req.Model)
		}
		if n <= 6 || n >= 10 {
			var tools []string
			for _, tool := range req.Tools {
				tools = append(tools, tool.Function.Name)
			}
			checkMCPNames(t, tools)
		}

		w.Header().Set("Content-Type", "text/event-stream")
		last := req.Messages[len(req.Messages)-1]
		expect := func(role, content string) {
			if last.Role != role || !strings.Contains(last.Content, content) {
				t.Errorf("request %d: got %+v, want %s containing %q", n, last, role, content)
			}
		}
		reply := func(content string) {
			fmt.Fprintf(w, `data: {"choices":[{"delta":{"content":%q},"finish_reason":"stop"}]}`+"\n\n", content)
		}
		call := func(tool, args string) {
			fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-%d","function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\n", n, tool, args)
		}
		write := func(name string) {
			expect("user", "Write "+name)
			call("write_file", fmt.Sprintf(`{"path":%q,"content":"approved content"}`, name))
		}
		switch n {
		case 1:
			expect("user", "Consult the fixture")
			call("fixture__small", "{}")
		case 2:
			expect("tool", "fixture-answer")
			reply("fixture confirmed")
		case 3:
			write("approved.txt")
		case 4:
			expect("tool", "Wrote approved.txt")
			reply("approval recorded")
		case 5:
			write("remembered.txt")
		case 6:
			expect("tool", "Wrote remembered.txt")
			reply("grant reused")
		case 7:
			expect("user", "Inspect project")
			reply("worker finding")
		case 8:
			expect("user", "Inspect approved.txt")
			reply("audit finding")
		case 9:
			expect("user", "Summarize")
			expect("user", "audit finding")
			reply("workflow report")
		case 10:
			checkOfflineResume(t, req.Messages)
			write("rejected.txt")
		case 11:
			expect("tool", "user rejected")
			reply("refusal recorded")
		default:
			t.Errorf("unexpected request %d", n)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":3}}`+"\n\ndata: [DONE]\n\n")
	})
}

func checkOfflineResume(t *testing.T, messages []runWireMessage) {
	t.Helper()
	if !wireMessagesContainInOrder(messages, []runWireMessage{
		{Role: "assistant", Content: "fixture confirmed"},
		{Role: "assistant", Content: "approval recorded"},
		{Role: "assistant", Content: "grant reused"},
	}) {
		t.Error("resumed request missing earlier replies")
	}
	var injected int
	for _, msg := range messages {
		if msg.Role == "user" && strings.Contains(msg.Content, "worker finding") {
			injected++
		}
		if strings.Contains(msg.Content, "workflow report") || strings.Contains(msg.Content, "audit finding") {
			t.Error("unrequested workflow result in foreground context")
		}
	}
	if injected != 1 {
		t.Errorf("resumed request contains %d injected results, want one", injected)
	}
}
