package app

import (
	"crypto/rand"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

const planUsage = "/plan [on|off|review|revise <changes>|approve <revision>|implement|verify <command>]"

// All plan data is private to the active chat. A review ID identifies one
// specific answer, even if a later revision happens to have the same text.
type planState struct {
	session, revision, text string
	reviewed, approved      bool
	drafting                string
	pending, running        *planCheck
	checks                  []planEvidence
}

// A pending prompt may have waited for native counting or a summary.
type planPrompt struct {
	session, revision string
	revise            bool
	policy            *permissions.Policy
}

// planModeInstruction is prepended to each turn while plan mode is on. It steers
// the model to research and propose a plan instead of trying (and being denied)
// to edit — the read_only policy already blocks mutations; this makes the
// behavior intentional rather than a wall of denials.
const planModeInstruction = "[Plan mode: research only. Do NOT edit files or run state-changing commands. Investigate using read-only tools, then present a concise, numbered plan with proposed verification steps. Stop for review and wait for separate implementation instructions.]\n\n"

// handlePlanCommand toggles read-only "plan mode". Bare /plan toggles; /plan on
// and /plan off are explicit.
func (a *App) handlePlanCommand(args []string, original ...string) (tea.Model, tea.Cmd) {
	if len(args) > 0 && args[0] != "on" && args[0] != "off" && args[0] != "done" {
		body := strings.Join(args[1:], " ")
		if len(original) > 0 {
			body = strings.TrimSpace(strings.TrimPrefix(slashCommandArguments(original[0], "plan"), args[0]))
		}
		return a.planAction(args[0], body)
	}
	if len(args) > 1 {
		a.conversation.AppendSystem("usage: " + planUsage)
		return a, nil
	}
	want := !a.planMode // bare toggle
	if len(args) > 0 {
		want = args[0] == "on"
	}

	if want == a.planMode {
		if a.planMode {
			a.conversation.AppendSystem("plan mode is already on — /plan off restores your previous permission profile")
		} else {
			a.conversation.AppendSystem("plan mode is already off")
		}
		return a, nil
	}
	if a.streaming {
		a.conversation.AppendSystem("finish or cancel the current turn (Ctrl+C) before changing plan mode")
		return a, nil
	}

	if want {
		a.planPrevProfile = a.sessionPermissionPolicy().Profile()
		if a.planPrevProfile != permissions.ProfileFull {
			a.preTrustPolicy = nil
		}
		a.setSessionPermissionPolicy(a.sessionPermissionPolicy().WithProfile(permissions.ProfileSafe))
		a.planMode = true
		a.refreshTopBar()
		a.conversation.AppendSystem("plan mode ON — read-only. Send your task, then use /plan review. Use /plan off to restore your previous permission profile.")
		return a, nil
	}

	a.setSessionPermissionPolicy(a.sessionPermissionPolicy().WithProfile(a.planPrevProfile))
	a.planMode = false
	a.refreshTopBar()
	a.conversation.AppendSystem("plan mode OFF — restored " + permissions.ProfileConfigName(a.planPrevProfile) + ". No plan was executed.")
	return a, nil
}

func (a *App) beginPlanTurn(opt turnOptions) {
	a.invalidatePlanEvidence()
	a.plan.drafting = ""
	if !a.planMode || a.currentPermissionPolicy().Profile() != permissions.ProfileSafe ||
		opt.goal != nil || opt.loopID != "" || opt.sourceLoopID != "" {
		return
	}
	if cur := a.deps.Sessions.Current(); cur != nil {
		// A failed replacement must never leave an old approval in force.
		a.plan = planState{drafting: cur.ID}
	}
}

func (a *App) invalidatePlanTurn() {
	a.plan.drafting = ""
	a.plan.pending = nil
}

func (a *App) finishPlanTurn() {
	id := a.plan.drafting
	a.plan.drafting = ""
	if id == "" || a.turnFailed || !a.planMode || a.currentPermissionPolicy().Profile() != permissions.ProfileSafe {
		return
	}
	cur := a.deps.Sessions.Current()
	if cur == nil || cur.ID != id || len(cur.Messages) == 0 {
		return
	}
	last := cur.Messages[len(cur.Messages)-1]
	if last.Role != provider.RoleAssistant || len(last.ToolCalls) != 0 || last.Content != a.lastAgentText {
		return
	}
	text := strings.TrimSpace(a.deps.Config.OutputFilter().Text(terminaltext.Clean(last.Content)))
	if text == "" || len(text) > 64<<10 {
		a.conversation.AppendSystem("Plan unavailable. Request a nonempty plan of at most 64 KiB.")
		return
	}
	a.plan = planState{session: id, revision: strings.ToLower(rand.Text()[:8]), text: text}
	a.conversation.AppendSystem("Draft ready · /plan review to inspect it or /plan revise <changes> to request a revision")
}

func (a *App) validPlanTurn(opt turnOptions) bool {
	req := opt.plan
	if req == nil {
		return true
	}
	cur := a.deps.Sessions.Current()
	policy := a.currentPermissionPolicy()
	safe := policy.Profile() == permissions.ProfileSafe
	if cur != nil && cur.ID == req.session && a.plan.session == req.session && req.revision == a.plan.revision && req.policy == policy &&
		(req.revise && a.planMode && safe || !req.revise && a.plan.approved && !a.planMode && !safe) {
		return true
	}
	a.conversation.AppendSystem("Plan or permission mode changed. Review the current plan and submit the command again.")
	return false
}

func (a *App) planAction(action, body string) (tea.Model, tea.Cmd) {
	if a.streaming {
		a.conversation.AppendSystem("plan: finish or cancel the active turn first")
		return a, nil
	}
	switch action {
	case "review", "implement":
		if body != "" {
			a.conversation.AppendSystem("usage: /plan " + action)
			return a, nil
		}
	case "revise", "approve", "verify":
		if body == "" {
			a.conversation.AppendSystem("usage: " + planUsage)
			return a, nil
		}
	default:
		a.conversation.AppendSystem("usage: " + planUsage)
		return a, nil
	}
	s := a.deps.Sessions.Current()
	p := &a.plan
	if s == nil || s.ID != p.session || p.text == "" {
		a.conversation.AppendSystem("No plan in this chat. Use /plan on and send a task.")
		return a, nil
	}
	if action == "review" {
		p.reviewed = true
		state := "draft"
		next := "/plan approve " + p.revision + " · /plan revise <changes>"
		if p.approved {
			state = "approved"
			next = "/plan implement · /plan verify <command>"
		}
		a.conversation.AppendSystem(fmt.Sprintf("Plan %s · %s\n%s\n\n%s\n%s", p.revision, state, p.text, next, p.report(s.UpdatedAt)))
		return a, nil
	}
	if a.fork != nil || a.worktreeBusy || a.goal.running() || len(a.loops) > 0 || len(a.queuedInputs) > 0 || a.queuePaused {
		a.conversation.AppendSystem("plan: finish active work, loops and queued prompts first")
		return a, nil
	}
	switch action {
	case "approve":
		if !p.reviewed || body != p.revision {
			a.conversation.AppendSystem("Review the current revision with /plan review before approving it.")
			return a, nil
		}
		p.approved = true
		a.conversation.AppendSystem("Approved plan " + p.revision + ". Tool permissions are unchanged. Leave plan mode with /plan off, then use /plan implement to proceed.")
		return a, nil
	case "revise":
		if !a.planMode {
			a.handlePlanCommand([]string{"on"})
		}
		p.approved = false
		p.reviewed = false
		p.revision = strings.ToLower(rand.Text()[:8])
		p.pending = nil
		p.checks = nil
		return a.sendPlanTurn(true, body)
	case "implement", "verify":
		if !p.approved {
			a.conversation.AppendSystem("plan: review and approve this revision first with /plan review")
			return a, nil
		}
		if a.planMode || a.currentPermissionPolicy().Profile() == permissions.ProfileSafe {
			a.conversation.AppendSystem("plan: read-only mode is active. /plan off restores the previous profile.")
			return a, nil
		}
		if action == "verify" {
			return a.verifyPlan(body, s)
		}
		return a.sendPlanTurn(false, "")
	}
	return a, nil
}

func (a *App) sendPlanTurn(revise bool, feedback string) (tea.Model, tea.Cmd) {
	p := a.plan
	label := "/plan implement"
	task := "Implement the reviewed plan under the current permissions. Plan approval does not grant permission for tools or confirm that checks passed."
	if revise {
		label = "/plan revise " + feedback
		task = "Revise the proposed plan and return the full updated plan. Requested changes:\n" + feedback
	}
	// Previously generated text must not gain @file expansion when reused.
	return a.startTurnWith(turnOptions{
		plan:     &planPrompt{session: p.session, revision: p.revision, revise: revise, policy: a.currentPermissionPolicy()},
		authored: true, emitUser: true, display: label,
		text: task + "\n\nPlan " + p.revision + ":\n" + p.text})
}
