package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/packetcode/packetcode/internal/computers"
	"github.com/packetcode/packetcode/internal/procrun"
	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/toolout"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

const (
	maxShellJobs         = 4
	shellHistory         = 16
	maxBackgroundSeconds = 86400
)

// ShellJobs belongs to a single local interactive session. Neither a job
// worker nor a remote session should inherit this manager in its registry.
type ShellJobs struct {
	mu      sync.Mutex
	backend *computers.LocalBackend
	filter  *redact.Filter
	session string
	jobs    []*shellJob
	closed  bool
}

type shellJob struct {
	id, command string
	cancel      context.CancelFunc
	done        chan struct{}
	mu          sync.Mutex
	status      string
	window      toolout.Window
}

func EnableShellJobs(reg *Registry, sessionID string, filter *redact.Filter) *ShellJobs {
	t := shellTool(reg)
	if t == nil || sessionID == "" {
		return nil
	}
	backend, ok := t.Backend.(*computers.LocalBackend)
	if !ok || backend == nil {
		return nil
	}
	if t.shells != nil {
		return t.shells
	}
	SetShellOutputFilter(reg, filter)
	t.shells = &ShellJobs{backend: backend, filter: filter, session: sessionID}
	for _, name := range []string{"job_status", "job_output", "job_kill"} {
		reg.Register(&shellJobTool{name: name, jobs: t.shells})
	}
	return t.shells
}

func ShellJobsFor(reg *Registry) *ShellJobs {
	if t := shellTool(reg); t != nil {
		return t.shells
	}
	return nil
}

// ResetSession clears conversational tool state even when there is no
// backup manager or local shell (for example, on an SSH workspace).
func ResetSession(reg *Registry, sessionID string) {
	if reg == nil {
		return
	}
	if raw, ok := reg.Get("todo_write"); ok {
		if todo, ok := raw.(*TodoWriteTool); ok {
			todo.store.Replace(nil)
		}
	}
	ResetShellJobs(reg, sessionID)
	if raw, ok := reg.Get("read_tool_output"); ok {
		if reader, ok := raw.(*ReadToolOutputTool); ok {
			if cmd := shellTool(reg); cmd == nil || cmd.output != reader.store {
				reader.store.Reset()
			}
		}
	}
}

// ResetShellJobs invalidates both job IDs and previous spill handles. A
// fork's copied history must not grant access to the original chat's logs.
func ResetShellJobs(reg *Registry, sessionID string) {
	t := shellTool(reg)
	if t == nil {
		return
	}
	if s := t.shells; s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.session == sessionID {
			return
		}
		if err := s.drainLocked(); err != nil {
			// A later chat must not gain control of an undrained command.
			s.closed = true
		}
		s.session = sessionID
	}
	t.output.Reset()
}

func (s *ShellJobs) Running() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.jobs, (*shellJob).running)
}

func (s *ShellJobs) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return s.drainLocked()
}

func (s *ShellJobs) drainLocked() error {
	jobs := s.jobs
	s.jobs = nil
	if len(jobs) == 0 {
		return nil
	}
	for _, j := range jobs {
		j.cancel()
	}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for _, j := range jobs {
		select {
		case <-j.done:
		case <-deadline.C:
			return errors.New("shell shutdown timed out, process teardown unconfirmed")
		}
	}
	return nil
}

func (s *ShellJobs) start(ctx context.Context, p executeCommandParams, cwd string) (ToolResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.session == "" {
		return shellError("session is closed")
	}
	if p.TimeoutSec < 0 || p.TimeoutSec > maxBackgroundSeconds {
		return shellError("background timeout_sec must be 1 to 86400 or omitted")
	}
	running := 0
	for _, j := range s.jobs {
		if j.running() {
			running++
		}
	}
	if running >= maxShellJobs {
		return shellError("four background commands already running. Use job_status or job_kill.")
	}
	if err := ctx.Err(); err != nil {
		return ToolResult{}, err
	}
	var lifetime context.Context
	var cancel context.CancelFunc
	if p.TimeoutSec == 0 {
		lifetime, cancel = context.WithCancel(context.Background())
	} else {
		lifetime, cancel = context.WithTimeout(context.Background(), time.Duration(p.TimeoutSec)*time.Second)
	}
	label := strings.Join(strings.Fields(s.filter.Text(terminaltext.Clean(p.Command))), " ")
	if runes := []rune(label); len(runes) > 120 {
		label = string(runes[:120]) + "…"
	}
	j := &shellJob{id: "sh_" + uuid.NewString()[:12], command: label, status: "running", cancel: cancel, done: make(chan struct{})}
	group := new(procrun.Group)
	writer := &shellOutput{dst: j, filter: s.filter}
	cmd, err := s.backend.StartShell(group, p.Command, cwd, writer)
	if err != nil {
		cancel()
		return shellError(s.filter.Text(err.Error()))
	}
	if len(s.jobs) >= shellHistory {
		i := slices.IndexFunc(s.jobs, func(j *shellJob) bool { return !j.running() })
		s.jobs = slices.Delete(s.jobs, i, i+1)
	}
	s.jobs = append(s.jobs, j)
	go j.wait(lifetime, cmd, group, writer)
	if err := ctx.Err(); err != nil {
		cancel()
		return ToolResult{}, err
	}
	return ToolResult{Content: fmt.Sprintf("Started background shell %s. Check job_status or job_output with this id. Use job_kill to stop it.", j.id),
		Metadata: map[string]any{"background": true, "id": j.id}}, nil
}

func (j *shellJob) running() bool {
	select {
	case <-j.done:
		return false
	default:
		return true
	}
}

func (j *shellJob) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.window.Write(p)
}

func (j *shellJob) wait(ctx context.Context, cmd *computers.ShellCommand, group *procrun.Group, writer *shellOutput) {
	defer close(j.done)
	defer j.cancel()
	stop := context.AfterFunc(ctx, func() {
		if _, err := group.Close(); err != nil {
			_ = cmd.Process.Kill()
		}
	})
	err := cmd.Wait()
	stop()
	outcome, closeErr := group.Close()
	writer.finish()
	status := "completed · exit 0"
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		status = "timed out · " + describeTeardown(&outcome)
	case ctx.Err() != nil:
		status = "shell exited after stop request · " + describeTeardown(&outcome)
	case err != nil:
		status = fmt.Sprintf("failed · exit %d", cmd.ProcessState.ExitCode())
	}
	if ctx.Err() == nil && (!outcome.Confirmed || closeErr != nil) {
		status += " · " + describeTeardown(&outcome)
	}
	j.mu.Lock()
	j.status = status
	j.mu.Unlock()
}

func (j *shellJob) summary() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return fmt.Sprintf("%s · %s · %s", j.id, j.status, j.command)
}

func (s *ShellJobs) findLocked(id string) (*shellJob, error) {
	for _, j := range s.jobs {
		if j.id == id {
			return j, nil
		}
	}
	return nil, errors.New("unknown or expired shell job id in this chat")
}

func (s *ShellJobs) Status(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id != "" {
		j, err := s.findLocked(id)
		if err != nil {
			return "", err
		}
		return j.summary(), nil
	}
	if len(s.jobs) == 0 {
		return "No background shell jobs in this chat.", nil
	}
	var lines []string
	for _, j := range s.jobs {
		lines = append(lines, j.summary())
	}
	return strings.Join(lines, "\n"), nil
}

func (s *ShellJobs) Output(id string, offset int64, limit int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.findLocked(id)
	if err != nil {
		return "", err
	}
	summary := j.summary()
	j.mu.Lock()
	page := j.window.Page(offset, limit)
	j.mu.Unlock()
	first := max(0, page.Total-toolout.InlineLimit)
	header := fmt.Sprintf("%s\nOutput bytes %d–%d of %d · next_offset %d", summary, page.Offset, page.Next, page.Total, page.Next)
	if first > 0 {
		header += fmt.Sprintf(" · first %d bytes expired", first)
	}
	return header + "\n" + page.Text, nil
}

func (s *ShellJobs) Stop(ctx context.Context, id string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	_, wait, err := s.RequestStop(id)
	if err != nil {
		return "", err
	}
	return wait(ctx)
}

// RequestStop signals a running shell synchronously and returns a waiter
// bound to this job, even if the chat changes while teardown is pending.
// A completed job returns its original outcome immediately.
func (s *ShellJobs) RequestStop(id string) (pending bool, wait func(context.Context) (string, error), err error) {
	s.mu.Lock()
	j, err := s.findLocked(id)
	s.mu.Unlock()
	if err != nil {
		return false, nil, err
	}
	const stopping = "stop requested · waiting for exit"
	j.mu.Lock()
	if j.status == "running" {
		j.status = stopping
	}
	pending = j.status == stopping
	j.mu.Unlock()
	if pending {
		j.cancel()
	}
	return pending, j.waitForExit, nil
}

func (j *shellJob) waitForExit(ctx context.Context) (string, error) {
	select {
	case <-j.done:
		return j.summary(), nil
	case <-ctx.Done():
		return "", fmt.Errorf("%s · stop requested, teardown unconfirmed: %w", j.id, ctx.Err())
	}
}

type shellJobTool struct {
	name string
	jobs *ShellJobs
}

func (t *shellJobTool) Name() string           { return t.name }
func (t *shellJobTool) RequiresApproval() bool { return t.name == "job_kill" }
func (t *shellJobTool) Description() string {
	switch t.name {
	case "job_status":
		return "List background shell jobs in this chat or check one by id."
	case "job_output":
		return "Read a page of filtered combined stdout/stderr from a background shell in this chat. Defaults to the latest 8192 bytes. The newest 256 KiB are retained."
	default:
		return "Stop one background shell from this chat by its job id. Never accepts arbitrary process IDs."
	}
}
func (t *shellJobTool) Schema() json.RawMessage {
	props := map[string]any{"id": map[string]any{"type": "string", "description": "Shell job id returned by execute_command with background:true."}}
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if t.name != "job_status" {
		schema["required"] = []string{"id"}
	}
	if t.name == "job_output" {
		props["offset"] = map[string]any{"type": "integer", "minimum": 0, "description": "Absolute byte offset. Omit for the tail."}
		props["limit"] = map[string]any{"type": "integer", "minimum": 1, "maximum": toolout.MaxPageBytes}
	}
	data, _ := json.Marshal(schema)
	return data
}

func shellError(message string) (ToolResult, error) {
	return ToolResult{Content: "shell job: " + message, IsError: true}, nil
}

func (t *shellJobTool) Execute(ctx context.Context, params json.RawMessage) (ToolResult, error) {
	var p struct {
		ID     string `json:"id"`
		Offset *int64 `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return shellError("invalid arguments")
	}
	if err := ctx.Err(); err != nil {
		return ToolResult{}, err
	}
	var text string
	var err error
	switch t.name {
	case "job_status":
		text, err = t.jobs.Status(p.ID)
	case "job_output":
		offset := int64(-1)
		if p.Offset != nil {
			if *p.Offset < 0 {
				return shellError("offset must be nonnegative")
			}
			offset = *p.Offset
		}
		if p.Limit < 0 || p.Limit > toolout.MaxPageBytes {
			return shellError("limit must be 1 to 32768")
		}
		text, err = t.jobs.Output(p.ID, offset, p.Limit)
	case "job_kill":
		stopCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		text, err = t.jobs.Stop(stopCtx, p.ID)
	}
	if err != nil {
		return shellError(err.Error())
	}
	return ToolResult{Content: text}, nil
}
