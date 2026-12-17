package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/computers"
	"github.com/packetcode/packetcode/internal/hooks"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

// Only the literal command a user typed can become a check. No shell text is
// extracted from a plan, tool output, goal decision or model response.
type planCheck struct {
	session, revision, code, command string
	updated, expires                 time.Time
	root                             os.FileInfo
	policy                           *permissions.Policy
	tool                             *tools.ExecuteCommandTool
}

type planEvidence struct {
	command, status, exit, detail string
	updated                       time.Time
}

type planCheckDone struct {
	check    *planCheck
	evidence planEvidence
}

const maxPlanChecks = 6

func (a *App) invalidatePlanEvidence() {
	a.plan.pending = nil
	for i := range a.plan.checks {
		a.plan.checks[i].updated = time.Time{}
	}
}

func (p *planState) report(updated time.Time) string {
	var b strings.Builder
	if len(p.checks) == 0 {
		b.WriteString("Verification · unverified · no local check recorded")
	} else {
		b.WriteString("Recent local checks · results apply to those commands at run time")
		for _, e := range p.checks {
			status := e.status
			if e.updated.IsZero() || !e.updated.Equal(updated) {
				status = "unverified · stale result (" + status + ")"
			}
			fmt.Fprintf(&b, "\n%q · %s · exit %s\n%s", e.command, status, e.exit, e.detail)
		}
	}
	if p.pending != nil && time.Now().Before(p.pending.expires) {
		fmt.Fprintf(&b, "\n%q · unverified · awaiting confirmation", p.pending.command)
	}
	return b.String()
}

func (a *App) verifyPlan(body string, s *session.Session) (tea.Model, tea.Cmd) {
	p := &a.plan
	pending := p.pending
	p.pending = nil // Each preview and each confirmation supersedes the old one.
	reject := func(reason string) (tea.Model, tea.Cmd) {
		a.conversation.AppendSystem("Plan check · unverified · " + reason)
		return a, nil
	}
	args := strings.Fields(body)
	run := args[0] == "--run"
	if run {
		if len(args) != 2 || pending == nil || !time.Now().Before(pending.expires) || args[1] != pending.code || pending.session != s.ID ||
			pending.revision != p.revision || !pending.updated.Equal(s.UpdatedAt) {
			return reject("Preview the exact command again with /plan verify <command>.")
		}
		body = pending.command
	}
	filter := a.deps.Config.OutputFilter()
	if len(body) > 2048 || !utf8.ValidString(body) || strings.IndexFunc(body, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 ||
		filter.Text(body) != body {
		return reject("Use a single visible command of up to 2048 bytes without embedded secrets.")
	}
	if a.deps.RemoteWorkspace || a.deps.ComputerID != "" || a.approver == nil || a.deps.Tools == nil ||
		session.ValidateWorkspace(s, "", a.deps.WorkingDir) != nil {
		return reject("Checks require an interactive local workspace.")
	}
	raw, _ := a.deps.Tools.Get("execute_command")
	tool, ok := raw.(*tools.ExecuteCommandTool)
	if !ok || tool == nil {
		return reject("Local command execution is unavailable.")
	}
	local, ok := tool.Backend.(*computers.LocalBackend)
	if !ok || local == nil {
		return reject("Local command execution is unavailable.")
	}
	root, err := os.Stat(a.deps.WorkingDir)
	dir, otherErr := os.Stat(local.Root())
	if err != nil || otherErr != nil || !root.IsDir() || !os.SameFile(root, dir) {
		return reject("Command workspace changed.")
	}
	params, err := json.Marshal(map[string]string{"command": body})
	if err != nil {
		return reject("Invalid command.")
	}
	policy := a.sessionPermissionPolicy()
	request := permissions.Request{ToolName: tool.Name(), RequiresApproval: true, Params: params}
	if decision := policy.Decide(request); decision.Decision == permissions.DecisionDeny {
		return reject("Permission denied. " + terminaltext.Clean(filter.Text(decision.Reason)))
	}
	if !run {
		code := strings.ToLower(rand.Text()[:8])
		for i := range p.checks {
			if p.checks[i].command == body {
				p.checks[i].updated = time.Time{}
			}
		}
		p.pending = &planCheck{
			session: s.ID, revision: p.revision, updated: s.UpdatedAt,
			code: code, command: body, root: root, policy: policy, tool: tool,
			expires: time.Now().Add(2 * time.Minute),
		}
		notice := tool.SandboxNotice()
		if notice == "" {
			notice = "Runs once with your account's permissions and may change files."
		}
		a.conversation.AppendSystem(fmt.Sprintf("Local shell check · plan %s · unverified\nDirectory %q\nCommand %q\n%s Confirm within two minutes with /plan verify --run %s", p.revision, filter.Text(local.Root()), body, notice, code))
		return a, nil
	}
	if pending.policy != policy || pending.tool != tool || !os.SameFile(pending.root, root) {
		return reject("Policy or workspace changed. Preview the command again.")
	}

	// The one-use confirmation satisfies an ask for this exact invocation.
	// It installs no permission rule, even in a session with bypass enabled.
	ctx, cancel := context.WithCancel(context.Background())
	ctx = a.withFileCheckpoints(ctx)
	// This check uses the shell directly, outside Agent.run. Activate the
	// same checkpoint scope so /rewind sees eligible edits made by tests.
	finishFiles := a.deps.Sessions.BeginFileCheckpoint(ctx)
	a.cancelTurn = cancel
	a.streaming = true
	a.turnFailed = false
	p.running = pending
	a.setOperation("verifying plan")
	hookRunner, approver := a.deps.Hooks, a.approver
	runCheck := func() tea.Msg {
		defer finishFiles()
		return planCheckDone{pending, pending.execute(ctx, request, hookRunner, approver, filter)}
	}
	return a, tea.Batch(a.spinner.Start("Verifying…"), runCheck)
}

func (c *planCheck) execute(ctx context.Context, request permissions.Request, runner *hooks.Runner, approver *uiApprover, filter *redact.Filter) planEvidence {
	e := planEvidence{command: c.command, status: "unverified", exit: "unknown", updated: c.updated}
	safe := func(text string) string {
		tail := terminaltext.New(2048)
		tail.Append(filter.Text(terminaltext.Clean(text)))
		return tail.String()
	}
	valid := func() bool {
		dir, err := os.Stat(c.tool.Backend.Root())
		return ctx.Err() == nil && err == nil && os.SameFile(c.root, dir) && approver.PermissionPolicy() == c.policy &&
			c.policy.Decide(request).Decision != permissions.DecisionDeny
	}
	if !valid() {
		e.detail = "Check cancelled or permissions changed."
		return e
	}
	payload := hooks.ToolPayload{ToolName: request.ToolName, ToolCallID: "plan-" + c.code, SessionID: c.session, Arguments: request.Params}
	if out, err := runner.RunPreToolUse(ctx, payload); err != nil {
		e.detail = safe("Pre-tool hook blocked verification. " + err.Error() + "\n" + out)
		return e
	}
	if !valid() {
		e.detail = "Check cancelled or permissions changed."
		return e
	}
	result, err := c.tool.Execute(ctx, request.Params)
	if err != nil {
		e.detail = safe(err.Error())
		return e
	}
	payload.Result = &hooks.ToolResult{Content: result.Content, IsError: result.IsError, Metadata: result.Metadata}
	_, postErr := runner.RunPostToolUse(ctx, payload)
	e.detail = safe(result.Content)
	code, hasCode := result.Metadata["exit_code"].(int)
	if hasCode && code >= 0 {
		e.exit = fmt.Sprint(code)
	}
	switch {
	case ctx.Err() != nil || result.Metadata["canceled"] == true || result.Metadata["timed_out"] == true:
		e.detail = safe("Interrupted check\n" + e.detail)
	case postErr != nil:
		e.detail = safe("Post-tool hook failed. " + postErr.Error())
	case !hasCode || code < 0:
		// Launch failures supply no trustworthy exit status.
	case code != 0 || result.IsError:
		e.status = "failed"
	default:
		e.status = "passed"
	}
	return e
}

func (a *App) finishPlanCheck(msg planCheckDone) (tea.Model, tea.Cmd) {
	p := &a.plan
	if msg.check == nil || p.running != msg.check {
		return a, nil
	}
	p.running = nil
	a.streaming = false
	if a.cancelTurn != nil {
		a.cancelTurn()
		a.cancelTurn = nil
	}
	a.spinner.Stop()
	a.clearOperation()
	s := a.deps.Sessions.Current()
	if s == nil || s.ID != msg.check.session || p.revision != msg.check.revision {
		a.pauseQueuedInputs()
		return a, nil
	}
	e := msg.evidence
	if a.turnFailed || !s.UpdatedAt.Equal(e.updated) {
		e.status = "unverified"
	}
	p.checks = slices.DeleteFunc(p.checks, func(old planEvidence) bool { return old.command == e.command })
	p.checks = append(p.checks, e)
	if len(p.checks) > maxPlanChecks {
		p.checks = p.checks[1:]
	}
	a.conversation.AppendSystem(fmt.Sprintf("Local check %q · %s · exit %s\n%s", e.command, e.status, e.exit, e.detail))
	if e.status != "passed" {
		a.pauseQueuedInputs()
	}
	return a.startNextQueuedInput()
}
