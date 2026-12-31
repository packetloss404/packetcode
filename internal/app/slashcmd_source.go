package app

import (
	"crypto/rand"
	"fmt"
	"path"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/workflow"
)

const evidenceUsage = "/evidence preview <path> [terms] | ask <id> <question>"
const repoReviewUsage = "/repo-review plan <path> [terms] | run <id>"

// Only the latest preview is valid. The code is generated locally after the
// source has been read and is never derived from repository-controlled bytes.
type sourcePlan struct {
	pinned             bool
	scope, terms, code string
	target             agent.EvidenceTurn
}

func (a *App) sourceAllowed() bool {
	_, _, err := a.instructionWorkspace()
	return err == nil && a.sessionPermissionPolicy().Decide(permissions.Request{ToolName: "read_file"}).Decision == permissions.DecisionAllow
}

func (a *App) handleSourceCommand(command string, args []string, raw string) (tea.Model, tea.Cmd) {
	pinned := command == "repo-review"
	usage, preview, send := evidenceUsage, "preview", "ask"
	if pinned {
		usage, preview, send = repoReviewUsage, "plan", "run"
	}
	if len(args) < 2 || (args[0] != preview && args[0] != send) || (args[0] == send && ((pinned && len(args) != 2) || (!pinned && len(args) < 3))) {
		a.conversation.AppendSystem("usage: " + usage)
		return a, nil
	}
	if !a.sourceAllowed() || (pinned && (a.jobs == nil || a.workflow == nil)) {
		a.conversation.AppendSystem("Requires a local chat with read_file allowed. Repository reviews also need background workflows.")
		return a, nil
	}
	if a.streaming || a.review != nil || a.queuePaused || len(a.queuedInputs) > 0 {
		a.conversation.AppendSystem("Finish the foreground operation and queued prompts first.")
		return a, nil
	}
	if args[0] == preview {
		a.sourcePlan = nil
		return a.beginReview(&reviewRequest{source: &sourcePlan{pinned: pinned, scope: args[1], terms: strings.Join(args[2:], " ")}})
	}
	plan := a.sourcePlan
	p, model := a.deps.Registry.Active()
	if plan == nil || plan.pinned != pinned || plan.code != args[1] || !plan.target.Matches(p, model, a.deps.Sessions.Current().ID) {
		a.conversation.AppendSystem("Missing or stale source preview. Make a fresh preview in this chat.")
		return a, nil
	}
	a.sourcePlan = nil
	r := &reviewRequest{source: plan, confirm: true}
	if !pinned {
		tail := slashCommandArguments(raw, command)
		for _, field := range args[:2] {
			tail = strings.TrimSpace(strings.TrimPrefix(tail, field))
		}
		r.question = tail
		if tail == "" {
			a.conversation.AppendSystem("usage: " + usage)
			return a, nil
		}
	}
	return a.beginReview(r)
}

func (a *App) finishSourceReview(msg reviewReady) (tea.Model, tea.Cmd) {
	r, src := msg.request, msg.preview
	plan := r.source
	p, model := a.deps.Registry.Active()
	root, _, err := a.instructionWorkspace()
	if err != nil || !a.sourceAllowed() || root != src.Root || a.queuePaused || len(a.queuedInputs) > 0 {
		a.conversation.AppendSystem("Workspace, policy or queue changed. Preview again.")
		return a, nil
	}
	if !r.confirm {
		plan.target = agent.EvidenceTurn{Provider: p, Model: model, Session: r.session, Source: src}
		plan.code = strings.ToLower(rand.Text()[:10])
		a.sourcePlan = plan
		tokens := a.contextMgr.EstimateTokens([]provider.Message{{Role: provider.RoleUser, Content: src.Payload()}})
		headline := fmt.Sprintf("Local preview · %s/%s · ~%d excerpt tokens · %s", r.slug, model, tokens, src.Coverage)
		action := "/evidence ask " + plan.code + " <question> · one turn and tool follow-ups"
		if plan.pinned {
			units := sourceUnits(src)
			headline += "\nHEAD " + src.Commit + " · tool-free component checks + synthesis"
			for i, u := range units {
				headline += fmt.Sprintf("\nUnit %d · %s", i+1, u.Label)
			}
			action = fmt.Sprintf("/repo-review run %s · %d background jobs · reviewed input saved in job history", plan.code, len(units)+1)
		}
		a.conversation.AppendSystem(headline + "\n" + src.Payload() + "\nEnd of untrusted source · " + action)
		return a, nil
	}
	if !plan.target.Matches(p, model, r.session) || src.Digest != plan.target.Source.Digest {
		a.conversation.AppendSystem("Stale source preview. Content, coverage or destination changed. Preview again.")
		return a, nil
	}
	if !plan.pinned {
		text := r.question + "\n\n[Reviewed source attached for this turn only. Excerpts omitted from saved history.]"
		return a.startTurnWith(turnOptions{display: r.question, text: text, authored: true, emitUser: true, evidence: &plan.target})
	}
	units := sourceUnits(src)
	msg.spec = workflow.RepositoryReview(src.Commit, src.Coverage, units, plan.target.Provider, model)
	msg.note = "Reviewing HEAD " + src.Commit + " · " + src.Coverage
	return a.dispatchReview(msg, len(units)+1)
}

// Group the selected ranges by directory, coalescing overflow into the
// smallest existing unit. A reviewer receives only the assigned excerpts.
func sourceUnits(src *tools.SourcePreview) []workflow.ReviewUnit {
	groups := map[string]int{}
	var units []workflow.ReviewUnit
	for _, x := range src.Excerpts {
		dir := path.Dir(x.Path)
		i, ok := groups[dir]
		if !ok {
			if len(units) < 4 {
				i = len(units)
				units = append(units, workflow.ReviewUnit{})
			} else {
				for j := range units {
					if len(units[j].Body) < len(units[i].Body) {
						i = j
					}
				}
			}
			groups[dir] = i
		}
		if units[i].Label != "" {
			units[i].Label += ", "
		}
		units[i].Label += fmt.Sprintf("%s:L%d-L%d %q", x.ID, x.First, x.Last, x.Path)
		units[i].Body += x.Text
	}
	return units
}

// Count completed jobs separately from source coverage. A successful model
// reply by itself does not establish that a defect was reproduced.
func (a *App) showRepositoryReceipt(run workflow.RunSnapshot, src *tools.SourcePreview) {
	units := sourceUnits(src)
	complete := 0
	var receipts []string
	for _, phase := range run.Phases {
		if phase.Name != "review" {
			continue
		}
		for _, step := range phase.Steps {
			for i, row := range step.Agents {
				if i >= len(units) {
					break
				}
				if row.HasJob && row.Job.State.IsSuccess() {
					complete++
				}
				receipts = append(receipts, fmt.Sprintf("Unit %d · /jobs %s · %s · %s", i+1, row.JobID, row.Job.State, units[i].Label))
			}
		}
	}
	a.conversation.AppendSystem(fmt.Sprintf("Static review · %s · %d/%d component jobs completed · no tests executed\n%s\n%s", src.Commit, complete, len(units), src.Coverage, strings.Join(receipts, "\n")))
}
