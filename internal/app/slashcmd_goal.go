package app

import (
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

const goalUsage = "/goal [--turns N] [--tokens N] <objective> [--done-when <criteria>]"

type goalState struct {
	finalTokens                                   int
	pendingText                                   string
	objective, criteria, session                  string
	turns, maxTurns, tokens, initial, unconfirmed int
	seen                                          map[string]bool
	progress, stopped                             string
}

func parseGoal(args []string) (*goalState, error) {
	g := &goalState{maxTurns: 5, seen: map[string]bool{}}
	flags := map[string]bool{}
	for len(args) > 0 && strings.HasPrefix(args[0], "--") {
		key := args[0]
		if (key != "--turns" && key != "--tokens") || len(args) < 2 || flags[key] {
			return nil, fmt.Errorf("usage: %s", goalUsage)
		}
		flags[key] = true
		n, err := strconv.ParseInt(args[1], 10, 32)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("%s requires a positive integer", key)
		}
		if key == "--turns" {
			g.maxTurns = int(n)
		} else {
			g.tokens = int(n)
		}
		args = args[2:]
	}
	for i, arg := range args {
		if arg != "--done-when" {
			continue
		}
		g.criteria = strings.Join(args[i+1:], " ")
		if g.criteria == "" || strings.Contains(g.criteria, "--done-when") {
			return nil, fmt.Errorf("give one completion criterion after --done-when")
		}
		args = args[:i]
		break
	}
	g.objective = strings.TrimSpace(strings.Join(args, " "))
	if g.objective == "" || strings.HasPrefix(g.objective, "/") {
		return nil, fmt.Errorf("usage: %s", goalUsage)
	}
	if g.criteria == "" {
		g.criteria = "Complete the requested task and verify the result."
	}
	return g, nil
}

func (g *goalState) running() bool { return g != nil && g.stopped == "" }

func (g *goalState) used(s *session.Session) int {
	if !g.running() {
		return g.finalTokens
	}
	if s == nil || s.ID != g.session {
		return 0
	}
	return max(0, s.TokenUsage.TotalInput+s.TokenUsage.TotalOutput-g.initial)
}

func (g *goalState) limit(s *session.Session) string {
	if s == nil || s.ID != g.session {
		return "session changed"
	}
	if g.tokens > 0 {
		if s.TokenUsage.UnconfirmedRequests > g.unconfirmed {
			return "usage unavailable"
		}
		if g.used(s) >= g.tokens {
			return "token budget reached"
		}
	}
	return ""
}

func (a *App) handleGoal(args []string) (tea.Model, tea.Cmd) {
	g := a.goal
	if len(args) == 0 || args[0] == "status" || args[0] == "stop" {
		if len(args) > 1 {
			a.conversation.AppendSystem("usage: /goal [status|stop]")
			return a, nil
		}
		if s := a.deps.Sessions.Current(); g == nil || s == nil || s.ID != g.session {
			a.conversation.AppendSystem("No goal in this chat. " + goalUsage)
			return a, nil
		}
		if len(args) == 1 && args[0] == "stop" && g.running() {
			a.finishGoal("stopped by user")
			if a.cancelTurn != nil {
				a.turnFailed = true
				a.cancelTurn()
				a.markOperationCancelling()
			}
			return a, nil
		}
		state := "running"
		if !g.running() {
			state = g.stopped
		}
		budget := ""
		if g.tokens > 0 {
			budget = fmt.Sprintf(" · %d/%d tokens", g.used(a.deps.Sessions.Current()), g.tokens)
		}
		a.conversation.AppendSystem(fmt.Sprintf("Goal · %s · turn %d/%d%s\n%s\nDone when: %s\nProgress: %s", state, g.turns, g.maxTurns, budget, g.objective, g.criteria, g.progress))
		return a, nil
	}
	if g.running() || a.streaming || a.fork != nil || a.review != nil || len(a.loops) > 0 || len(a.queuedInputs) > 0 || a.queuePaused {
		a.conversation.AppendSystem("goal: finish current work, loops and queued prompts first")
		return a, nil
	}
	g, err := parseGoal(args)
	if err != nil {
		a.conversation.AppendSystem("goal: " + err.Error())
		return a, nil
	}
	s := a.deps.Sessions.Current()
	if s == nil {
		a.conversation.AppendSystem("goal: no active chat")
		return a, nil
	}
	g.session = s.ID
	g.initial = s.TokenUsage.TotalInput + s.TokenUsage.TotalOutput
	g.unconfirmed = s.TokenUsage.UnconfirmedRequests
	a.goal = g
	return a.runGoal()
}

func (a *App) runGoal() (tea.Model, tea.Cmd) {
	g := a.goal
	g.turns++
	text := fmt.Sprintf("Objective: %s\nDone when: %s\nGoal turn %d of %d. Work toward the objective and verify results. End with %s{\"version\":1,\"decision\":\"stop\",\"reason\":\"evidence or blocker\"}%s. Use decision \"continue\" only when you made concrete progress and another turn is required. Give a short distinct progress report in reason. Stop if blocked or awaiting input.", g.objective, g.criteria, g.turns, g.maxTurns, loopDecisionOpen, loopDecisionClose)
	a.conversation.AppendSystem(fmt.Sprintf("Goal · turn %d/%d · /goal status · /goal stop", g.turns, g.maxTurns))
	return a.startTurnWith(turnOptions{text: text, display: g.objective, emitUser: g.turns == 1, goal: g})
}

func (a *App) finishGoal(reason string) {
	g := a.goal
	if !g.running() {
		return
	}
	g.finalTokens = g.used(a.deps.Sessions.Current())
	g.stopped = reason
	// Automatic compaction may have deferred this prompt. Drop only its
	// continuation, preserving any unrelated prompts queued by the user.
	kept := a.queuedInputs[:0]
	for _, q := range a.queuedInputs {
		if q.goal != g {
			kept = append(kept, q)
		}
	}
	a.queuedInputs = kept
	if len(kept) == 0 {
		a.queuePaused = false
	}
	a.refreshTopBar()
	a.conversation.AppendSystem("Goal stopped · " + reason)
}

func (a *App) goalDone() tea.Cmd {
	g := a.goal
	if !g.running() {
		return nil
	}
	if a.turnFailed {
		why := g.limit(a.deps.Sessions.Current())
		if why == "" {
			why = "turn failed or cancelled"
		}
		a.finishGoal(why)
		return nil
	}
	stop, reason, valid := parseLoopDecision(a.lastAgentText)
	reason = truncOneLine(a.deps.Config.OutputFilter().Text(terminaltext.Clean(reason)), 360)
	if !valid || reason == "" {
		a.finishGoal("missing progress or completion decision")
		return nil
	}
	g.progress = reason
	key := strings.ToLower(reason)
	switch {
	case stop:
		a.finishGoal("model report · unverified · " + reason)
	case g.seen[key]:
		a.finishGoal("no new progress · " + reason)
	case len(a.queuedInputs) > 0:
		a.finishGoal("yielding to queued prompts")
	case g.turns >= g.maxTurns:
		a.finishGoal("turn budget reached · " + reason)
	default:
		if why := g.limit(a.deps.Sessions.Current()); why != "" {
			a.finishGoal(why)
			return nil
		}
		g.seen[key] = true
		a.conversation.AppendSystem("Goal progress · " + reason)
		_, cmd := a.runGoal()
		return cmd
	}
	return nil
}

// Hold only a possible closing decision out of live scrollback. A split
// delimiter must not leak its JSON into the visible answer. The original
// text is still available to the parser and the session.
func (g *goalState) visibleText(delta string) string {
	s := g.pendingText + delta
	if i := strings.Index(s, loopDecisionOpen); i >= 0 && len(s)-i <= 4096 {
		g.pendingText = s[i:]
		return s[:i]
	}
	for n := min(len(s), len(loopDecisionOpen)-1); n > 0; n-- {
		if strings.HasSuffix(s, loopDecisionOpen[:n]) {
			g.pendingText = s[len(s)-n:]
			return s[:len(s)-n]
		}
	}
	g.pendingText = ""
	return s
}

func (a *App) flushGoalText() {
	if a.goal == nil || a.goal.pendingText == "" {
		return
	}
	tail := a.goal.pendingText
	a.goal.pendingText = ""
	if _, _, ok := parseLoopDecision(tail); ok {
		return
	}
	if p, model := a.deps.Registry.Active(); p != nil {
		a.conversation.AppendAgentText(model, p.Slug(), tail)
	}
}
