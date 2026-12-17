package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

// runProgressEvent is the v1 stdout contract. Keep a positive list of fields
// here so extending AgentEvent cannot accidentally export tool payloads,
// model reasoning, prompts or internal diagnostics.
type runProgressEvent struct {
	SchemaVersion int             `json:"schema_version"`
	Sequence      int             `json:"sequence"`
	Type          string          `json:"type"`
	ElapsedMS     int64           `json:"elapsed_ms"`
	SessionID     string          `json:"session_id,omitempty"`
	Provider      string          `json:"provider,omitempty"`
	Model         string          `json:"model,omitempty"`
	ToolIndex     int             `json:"tool_index,omitempty"`
	Tool          string          `json:"tool,omitempty"`
	OK            *bool           `json:"ok,omitempty"`
	Usage         *runUsage       `json:"usage,omitempty"`
	Quote         *provider.Quote `json:"quote,omitempty"`
	ExitCode      *int            `json:"exit_code,omitempty"`
	Output        *string         `json:"output,omitempty"`
	ErrorKind     string          `json:"error_kind,omitempty"`
	Error         string          `json:"error,omitempty"`
}

// A single consumer owns this stream. Write complete lines immediately,
// stopping the active run on the first lost or incomplete record.
type runProgress struct {
	out        io.Writer
	cancel     context.CancelFunc
	started    time.Time
	filter     *redact.Filter
	err        error
	sequence   int
	toolIndex  int
	responding bool
}

func runJSONLines(parent context.Context, opts runCommandOptions, stdout, stderr io.Writer) int {
	// On Unix the default SIGPIPE handling for fd 1 would otherwise exit
	// before the agent could cancel its work and close the runtime.
	if f, ok := stdout.(*os.File); ok && f == os.Stdout {
		broken := make(chan os.Signal, 1)
		signal.Notify(broken, syscall.SIGPIPE)
		defer signal.Stop(broken)
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	p := &runProgress{out: stdout, cancel: cancel, started: time.Now(), filter: (&config.Config{}).OutputFilter()}
	opts.Progress = p
	p.write(runProgressEvent{Type: "run.started"})
	if p.err != nil {
		return progressWriteFailure(stderr)
	}
	result, err := executeRunCommand(ctx, opts, runDiagnostics{stderr, p})
	if p.err != nil {
		return progressWriteFailure(stderr)
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	code := p.finish(result, err, stderr)
	if p.err != nil {
		return progressWriteFailure(stderr)
	}
	return code
}

func progressWriteFailure(stderr io.Writer) int {
	fmt.Fprintln(stderr, "packetcode run: could not write JSON Lines output")
	return runExitError
}

func (p *runProgress) write(event runProgressEvent) {
	if p.err != nil {
		return
	}
	p.sequence++
	event.SchemaVersion = 1
	event.Sequence = p.sequence
	event.ElapsedMS = time.Since(p.started).Milliseconds()
	line, err := json.Marshal(event)
	if err == nil {
		line = append(line, '\n')
		var n int
		n, err = p.out.Write(line)
		if err == nil && n != len(line) {
			err = io.ErrShortWrite
		}
	}
	if err != nil {
		p.err = err
		p.cancel()
	}
}

func (p *runProgress) safe(text string) string {
	return p.filter.Text(terminaltext.Clean(text))
}

// Runtime startup messages and cleanup warnings use stderr only.
type runDiagnostics struct {
	out io.Writer
	p   *runProgress
}

func (d runDiagnostics) Write(b []byte) (int, error) {
	if _, err := io.WriteString(d.out, d.p.safe(string(b))); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (p *runProgress) identity(kind string, result runResult) runProgressEvent {
	return runProgressEvent{
		Type: kind, SessionID: p.safe(result.SessionID),
		Provider: p.safe(result.Provider), Model: p.safe(result.Model),
	}
}

func (p *runProgress) session(result runResult) error {
	p.write(p.identity("session.started", result))
	return p.err
}

func (p *runProgress) observe(event agent.AgentEvent) {
	if p.err != nil {
		return
	}
	tool := func(kind string) runProgressEvent {
		return runProgressEvent{Type: kind, ToolIndex: p.toolIndex, Tool: progressToolName(event.ToolCall.Name)}
	}
	var row runProgressEvent
	switch event.Type {
	case agent.EventTextDelta:
		// A candidate answer can become a tool preamble. Never expose its
		// text until a successful terminal event, then filter it as a whole.
		if p.responding || event.Text == "" {
			return
		}
		p.responding = true
		row.Type = "response.started"
	case agent.EventToolCallProposed:
		p.responding = false
		p.toolIndex++
		row = tool("tool.proposed")
	case agent.EventToolCallApproved:
		row = tool("tool.approved")
	case agent.EventToolCallRejected:
		row = tool("tool.rejected")
	case agent.EventToolCallExecuted:
		row = tool("tool.completed")
		ok := !event.ToolResult.IsError
		row.OK = &ok
	case agent.EventUsageUpdate:
		row.Type = "usage"
		row.Usage = &runUsage{
			InputTokens: event.Usage.InputTokens, OutputTokens: event.Usage.OutputTokens,
			CacheCreationInputTokens: event.Usage.CacheCreationInputTokens,
			CacheReadInputTokens:     event.Usage.CacheReadInputTokens,
		}
		if event.Quote != nil {
			q := *event.Quote
			q.Source, q.Tier = p.safe(q.Source), p.safe(q.Tier)
			row.Quote = &q
		}
	case agent.EventUsageUnconfirmed:
		row.Type = "usage.unconfirmed"
		row.Usage = &runUsage{UnconfirmedRequests: 1}
	default:
		return
	}
	p.write(row)
}

// Tool names and call IDs come from a model or MCP server. Expose only known
// built-ins and use an invocation-local ordinal for correlation.
func progressToolName(name string) string {
	switch name {
	case "read_file", "write_file", "patch_file", "execute_command", "search_codebase",
		"list_directory", "list_symbols", "repo_map", "find_definition", "find_references",
		"get_diagnostics", "doctor", "lsp_diagnostics", "lsp_navigation", "read_tool_output", "todo_write",
		"skill", "fetch", "web_search":
		return name
	default:
		return "other"
	}
}

func (p *runProgress) finish(result runResult, err error, stderr io.Writer) int {
	row := p.identity("result", result)
	code, ok := 0, err == nil
	row.OK, row.ExitCode, row.Usage = &ok, &code, &result.Usage
	if result.Usage.UnconfirmedRequests > 0 {
		fmt.Fprintln(stderr, agent.UnconfirmedUsage)
	}
	if ok {
		output := p.safe(result.Output)
		row.Output = &output
	} else {
		// An error can contain an arbitrary provider body, local paths, a
		// failed prompt hook or private tool output. Only export fixed text.
		var public error
		switch {
		case errors.Is(err, context.Canceled):
			code, row.ErrorKind, public = runExitCanceled, "canceled", context.Canceled
		case errors.Is(err, errRunApprovalUnavailable):
			code, row.ErrorKind, public = runExitApprovalUnavailable, "approval_required", errRunApprovalUnavailable
		case errors.Is(err, context.DeadlineExceeded):
			code, row.ErrorKind, public = runExitError, "timeout", context.DeadlineExceeded
		case errors.Is(err, provider.ErrDeliveryUncertain), errors.Is(err, agent.ErrUnconfirmedUsage):
			code, row.ErrorKind, public = runExitError, "usage_unconfirmed", agent.ErrUnconfirmedUsage
		case result.SessionID == "":
			code, row.ErrorKind, public = runExitError, "setup_failed", errors.New("could not start run. Check configuration with packetcode doctor")
		default:
			code, row.ErrorKind, public = runExitError, "run_failed", errors.New("agent run failed. Review saved history before retrying")
		}
		row.Error = public.Error()
		writeRunFailure(stderr, runResult{SessionID: row.SessionID}, public)
	}
	p.write(row)
	return code
}
