package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/packetcode/packetcode/internal/computers"
	"github.com/packetcode/packetcode/internal/procrun"
	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/sandbox"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/toolout"
)

const (
	defaultExecTimeout = 60 * time.Second
	maxExecTimeout     = 10 * time.Minute

	// streamChunkFlushBytes bounds how large a single live chunk grows before
	// it is flushed to the sink even without a newline. Keeps chunks reasonably
	// sized (one screenful-ish) so the UI is not flooded by tiny writes nor
	// starved by a command that never emits a newline.
	streamChunkFlushBytes = 4 * 1024
)

type ExecuteCommandTool struct {
	Root       string
	Backend    computers.RuntimeBackend
	backendErr error
	output     *toolout.Store
	filter     *redact.Filter
	shells     *ShellJobs
	profile    sandbox.Profile
}

// WithSandbox is used at construction, before background shells can retain
// the backend. Never substitute an ordinary shell for a requested profile.
func (t *ExecuteCommandTool) WithSandbox(profile sandbox.Profile) *ExecuteCommandTool {
	t.profile = profile
	if local, ok := t.Backend.(*computers.LocalBackend); ok && local != nil {
		t.Backend = local.WithShellProfile(profile)
	} else if profile.Enabled() && t.backendErr == nil {
		t.backendErr = fmt.Errorf("shell sandbox %s is unavailable on remote workspaces", profile)
	}
	return t
}

func (t *ExecuteCommandTool) SandboxProfile() sandbox.Profile { return t.profile }

func (t *ExecuteCommandTool) SandboxNotice() string {
	if !t.profile.Enabled() {
		return ""
	}
	if t.backendErr != nil {
		return "Shell sandbox required. Shell execution is unavailable on this backend."
	}
	return "Local shell sandbox: " + string(t.profile) + " · isolated network · workspace files readable"
}

func NewExecuteCommandTool(root string) *ExecuteCommandTool {
	backend, err := computers.NewLocalBackend(root)
	return &ExecuteCommandTool{Root: root, Backend: backend, backendErr: err}
}

func NewExecuteCommandToolWithBackend(backend computers.RuntimeBackend) *ExecuteCommandTool {
	if backend == nil {
		return &ExecuteCommandTool{backendErr: fmt.Errorf("runtime backend is nil")}
	}
	return &ExecuteCommandTool{Root: backend.Root(), Backend: backend}
}

func (*ExecuteCommandTool) Name() string           { return "execute_command" }
func (*ExecuteCommandTool) RequiresApproval() bool { return true }
func (t *ExecuteCommandTool) Schema() json.RawMessage {
	return executeCommandSchema(t.runtimeSafetyText(), t.shells != nil)
}
func (t *ExecuteCommandTool) Description() string {
	desc := "Execute a shell command and capture stdout+stderr. Requires user approval. " + t.runtimeSafetyText()
	if t.shells != nil {
		desc += " For long builds or dev servers use background:true without shell detachment, then job_status, job_output and job_kill."
	}
	return desc
}

type executeCommandParams struct {
	Command    string `json:"command"`
	CWD        string `json:"cwd,omitempty"`
	TimeoutSec int    `json:"timeout_sec,omitempty"`
	Background bool   `json:"background,omitempty"`
}

// Execute runs the command and returns its bounded combined output. It is the
// non-streaming entry point; it delegates to ExecuteStreaming with a nil sink.
func (t *ExecuteCommandTool) Execute(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
	return t.ExecuteStreaming(ctx, raw, nil)
}

// ExecuteStreaming runs the command, teeing live stdout/stderr to sink as the
// process produces output, and returns the same bounded ToolResult that Execute
// would. A nil sink disables live streaming and is equivalent to Execute.
func (t *ExecuteCommandTool) ExecuteStreaming(ctx context.Context, raw json.RawMessage, sink OutputSink) (ToolResult, error) {
	var p executeCommandParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return ToolResult{}, fmt.Errorf("execute_command: parse params: %w", err)
	}
	if strings.TrimSpace(p.Command) == "" {
		return ToolResult{Content: "execute_command: command is empty", IsError: true}, nil
	}
	if t.backendErr != nil {
		return ToolResult{Content: "execute_command: " + t.filter.Text(t.backendErr.Error()), IsError: true}, nil
	}

	cwd := t.Backend.Root()
	cwdArg := "."
	if p.CWD != "" {
		resolved, err := t.Backend.Resolve(ctx, p.CWD, false)
		if err != nil {
			return ToolResult{Content: "execute_command: " + t.filter.Text(err.Error()), IsError: true}, nil
		}
		cwd = resolved
		cwdArg = p.CWD
	}

	if p.Background {
		if t.shells == nil {
			return ToolResult{Content: "Background shells are available only in a local interactive chat.", IsError: true}, nil
		}
		return t.shells.start(ctx, p, cwdArg)
	}
	timeout := defaultExecTimeout
	if p.TimeoutSec > 0 {
		timeout = time.Duration(min(p.TimeoutSec, int(maxExecTimeout/time.Second))) * time.Second
	}

	capture := t.output.NewStream(t.Name())
	_, _ = io.WriteString(capture, "$ "+t.filter.Text(p.Command)+"\n")
	if cwd != t.Root {
		_, _ = io.WriteString(capture, "(cwd: "+t.filter.Text(cwd)+")\n")
	}
	var dst io.Writer = capture
	var chunker *chunkWriter
	if sink != nil {
		chunker = newChunkWriter(sink)
		dst = io.MultiWriter(capture, chunker)
	}
	writer := shellOutput{dst: dst, filter: t.filter}
	if !t.shells.Running() {
		defer session.BeginShellCheckpoint(ctx)()
	}
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	execResult, runErr := t.Backend.Execute(cmdCtx, p.Command, cwdArg, &writer)
	writer.finish()
	if chunker != nil {
		chunker.flush()
	}
	if writer.needsNewline {
		_, _ = io.WriteString(capture, "\n")
	}
	exitCode := execResult.ExitCode
	if runErr != nil {
		exitCode = -1
	}

	timedOut := cmdCtx.Err() == context.DeadlineExceeded
	canceled := cmdCtx.Err() == context.Canceled
	var b strings.Builder
	teardown := describeTeardown(execResult.Teardown)
	switch {
	case timedOut:
		fmt.Fprintf(&b, "[timed out after %s; %s]\n", timeout, teardown)
	case canceled:
		fmt.Fprintf(&b, "[canceled; %s]\n", teardown)
	case exitCode == 0:
		b.WriteString("[exit 0]")
	default:
		fmt.Fprintf(&b, "[exit %d]", exitCode)
	}

	if runErr != nil {
		fmt.Fprintf(&b, "\n[backend error: %s]", runErr)
	}
	_, _ = io.WriteString(capture, t.filter.Text(b.String()))
	text, truncated := capture.Finish()
	isError := timedOut || canceled || exitCode != 0 || runErr != nil
	return ToolResult{
		Content: text,
		IsError: isError,
		Metadata: map[string]any{
			"exit_code": exitCode,
			"timed_out": timedOut,
			"canceled":  canceled,
			"truncated": truncated,
			"cwd":       t.filter.Text(cwd),
			"teardown":  teardownMetadata(execResult.Teardown),
		},
	}, nil
}

func (t *ExecuteCommandTool) runtimeSafetyText() string {
	if notice := t.SandboxNotice(); notice != "" {
		return notice + ". The project is mounted at /workspace. This profile only covers shell commands."
	}
	if t.Backend != nil && t.Backend.Kind() == computers.KindSSH {
		return "Runs through the remote host's POSIX login shell inside the pinned Packet Computer workspace. Large output has a head and tail. Use read_tool_output when a handle is provided."
	}
	return ExecuteRuntimeSafetyText()
}

// chunkWriter is an io.Writer that batches a child process's output into
// reasonably sized chunks and forwards each to an OutputSink for live display.
// It flushes on newlines and whenever the pending buffer reaches
// streamChunkFlushBytes, so the UI receives whole lines promptly without being
// flooded by byte-at-a-time writes. It never returns an error and never blocks
// the caller beyond the sink's own WriteChunk, so it cannot stall the os/exec
// pipe-draining goroutine or interfere with the bounded result/cancellation.
type chunkWriter struct {
	sink OutputSink
	mu   sync.Mutex
	pend []byte
}

func newChunkWriter(sink OutputSink) *chunkWriter {
	return &chunkWriter{sink: sink}
}

func (w *chunkWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pend = append(w.pend, p...)
	// Emit everything up to and including the last newline as one chunk; keep
	// any trailing partial line buffered until the next write or final flush.
	if nl := lastIndexByte(w.pend, '\n'); nl >= 0 {
		w.emitLocked(w.pend[:nl+1])
		rest := w.pend[nl+1:]
		w.pend = append(w.pend[:0], rest...)
	}
	// Guard against a command that emits a very long line with no newline.
	if len(w.pend) >= streamChunkFlushBytes {
		w.emitLocked(w.pend)
		w.pend = w.pend[:0]
	}
	return len(p), nil
}

// flush emits any buffered trailing output (a final line with no newline).
func (w *chunkWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.pend) > 0 {
		w.emitLocked(w.pend)
		w.pend = w.pend[:0]
	}
}

func (w *chunkWriter) emitLocked(b []byte) {
	if len(b) == 0 {
		return
	}
	w.sink.WriteChunk(string(b))
}

func lastIndexByte(b []byte, c byte) int {
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] == c {
			return i
		}
	}
	return -1
}

func executeCommandSchema(safety string, background bool) json.RawMessage {
	desc := "Shell command to execute. " + safety
	properties := map[string]any{
		"command": map[string]any{"type": "string", "description": desc},
		"cwd": map[string]any{
			"type":        "string",
			"description": "Working directory relative to project root. Defaults to project root.",
		},
		"timeout_sec": map[string]any{
			"type":        "integer",
			"description": "Maximum execution time in seconds. Default 60, max 600.",
		},
	}
	if background {
		properties["background"] = map[string]any{"type": "boolean", "description": "Run in this chat after the current turn. Defaults to false. Use job_status, job_output and job_kill with the returned id."}
		properties["timeout_sec"] = map[string]any{"type": "integer", "description": "Foreground default 60, max 600. Background default until session ends, optional 1 to 86400 seconds."}
	}
	raw, _ := json.Marshal(map[string]any{"type": "object", "properties": properties, "required": []string{"command"}})
	return raw
}

func ExecuteRuntimeSafetyText() string {
	return shellRuntimeInfo().SafetyText()
}

type ShellRuntimeInfo struct {
	OS          string
	Default     string
	PowerShell  bool
	CMD         bool
	WSL         bool
	GitBash     bool
	GitBashPath string
}

func DetectShellRuntime() ShellRuntimeInfo {
	return shellRuntimeInfo()
}

func shellRuntimeInfo() ShellRuntimeInfo {
	info := ShellRuntimeInfo{OS: runtime.GOOS}
	if runtime.GOOS == "windows" {
		info.Default = "cmd /C"
		_, info.CMD = lookPath("cmd")
		_, info.PowerShell = lookPath("powershell")
		if !info.PowerShell {
			_, info.PowerShell = lookPath("pwsh")
		}
		_, info.WSL = lookPath("wsl")
		if p, ok := lookPath("bash"); ok {
			info.GitBash = strings.Contains(strings.ToLower(p), "git")
			info.GitBashPath = p
		}
		return info
	}
	info.Default = "sh -c"
	if p, ok := lookPath("bash"); ok {
		info.GitBash = true
		info.GitBashPath = p
	}
	return info
}

func (i ShellRuntimeInfo) SafetyText() string {
	if i.OS != "windows" {
		return "Runs through sh -c on this host; use explicit interpreters for shell-specific syntax. Large output has a head and tail. Use read_tool_output when a handle is provided."
	}
	available := []string{}
	if i.PowerShell {
		available = append(available, "PowerShell")
	}
	if i.CMD {
		available = append(available, "CMD")
	}
	if i.WSL {
		available = append(available, "WSL")
	}
	if i.GitBash {
		available = append(available, "Git Bash")
	}
	if len(available) == 0 {
		available = append(available, "CMD-compatible shell")
	}
	return fmt.Sprintf("Runs through %s on this Windows host. For PowerShell, WSL, or Git Bash syntax, invoke that runtime explicitly (for example powershell -NoProfile -Command ..., wsl ..., or bash -lc ...). Available: %s. Large output has a head and tail. Use read_tool_output when a handle is provided.", i.Default, strings.Join(available, ", "))
}

func lookPath(file string) (string, bool) {
	p, err := exec.LookPath(file)
	if err == nil {
		return p, true
	}
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(file), ".exe") {
		if p, err := exec.LookPath(file + ".exe"); err == nil {
			return p, true
		}
	}
	if runtime.GOOS == "windows" && file == "bash" {
		for _, base := range []string{
			os.Getenv("ProgramFiles"),
			os.Getenv("ProgramFiles(x86)"),
			os.Getenv("LOCALAPPDATA"),
		} {
			if base == "" {
				continue
			}
			candidate := base + `\Git\bin\bash.exe`
			if _, err := os.Stat(candidate); err == nil {
				return candidate, true
			}
		}
	}
	return "", false
}

// describeTeardown turns kill evidence into one honest clause. The previous
// wording said cancellation was "requested", which is true of every case and
// therefore tells the reader nothing: it reads identically whether the process
// is gone or still running.
func describeTeardown(outcome *procrun.KillOutcome) string {
	if outcome == nil {
		return "process tree cancellation requested, outcome unknown"
	}
	if outcome.Confirmed {
		if outcome.Method == procrun.KillMethodSSHGroup {
			return "remote process group stopped (ssh-process-group), detached processes outside the group are unverified"
		}
		return "process tree stopped (" + string(outcome.Method) + ")"
	}
	detail := outcome.Reason
	if len(outcome.Survivors) > 0 {
		detail = fmt.Sprintf("%d process(es) still alive: %v", len(outcome.Survivors), outcome.Survivors)
	}
	if detail == "" {
		detail = "no evidence either way"
	}
	return "process tree NOT confirmed stopped (" + string(outcome.Method) + "): " + detail
}

// teardownMetadata mirrors describeTeardown for structured consumers. A nil
// outcome yields nil rather than a zero value, so "no teardown happened" is
// not reported as an unconfirmed one.
func teardownMetadata(outcome *procrun.KillOutcome) map[string]any {
	if outcome == nil {
		return nil
	}
	meta := map[string]any{
		"method":    string(outcome.Method),
		"confirmed": outcome.Confirmed,
	}
	if outcome.Reason != "" {
		meta["reason"] = outcome.Reason
	}
	if len(outcome.Survivors) > 0 {
		meta["survivors"] = outcome.Survivors
	}
	return meta
}
