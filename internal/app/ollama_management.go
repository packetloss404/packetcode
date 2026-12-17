package app

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/ollama"
	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

const ollamaUsage = "/ollama [status|models|ps|pull <model>|cancel|remove <model> [--yes]]"

var ollamaName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,254}$`)

func validOllamaName(name string) bool {
	return ollamaName.MatchString(name) && !strings.Contains(name, "..") && !strings.Contains(name, "//")
}

func (a *App) ollamaError(err error) {
	message := a.deps.Config.OutputFilter().Text(terminaltext.Clean(err.Error()))
	a.conversation.AppendSystem("ollama: " + truncOneLine(message, 280))
}

type ollamaPull struct {
	ctx           context.Context
	cancel        context.CancelFunc
	model, status string
	filter        *redact.Filter
}

type ollamaPullMsg struct {
	owner  *ollamaPull
	stream <-chan ollama.PullProgress
	frame  ollama.PullProgress
	err    error
}

func (a *App) startOllamaPull(op *ollama.Provider, model string) tea.Cmd {
	if a.ollamaPull != nil {
		a.conversation.AppendSystem("ollama: already pulling a model · /ollama cancel to stop")
		return nil
	}
	if a.ollamaRemoval != nil && a.ollamaRemoval.busy {
		a.conversation.AppendSystem("ollama: wait for the removal request to finish")
		return nil
	}
	a.ollamaRemoval = nil
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	p := &ollamaPull{ctx: ctx, cancel: cancel, model: model, status: "connecting", filter: a.deps.Config.OutputFilter()}
	a.ollamaPull = p
	a.conversation.AppendSystem(p.filter.Text("ollama: pulling " + model + " · /ollama cancel to stop"))
	return func() tea.Msg {
		stream, err := op.PullModel(ctx, model)
		if err != nil {
			return ollamaPullMsg{owner: p, err: err}
		}
		return p.next(stream)()
	}
}

func (p *ollamaPull) next(stream <-chan ollama.PullProgress) tea.Cmd {
	return func() tea.Msg {
		frame, ok := <-stream
		if !ok && p.ctx.Err() == nil {
			return ollamaPullMsg{owner: p, err: errors.New("download ended without confirmation")}
		}
		return ollamaPullMsg{owner: p, stream: stream, frame: frame}
	}
}

func (p *ollamaPull) hint(width int) string {
	if p.ctx.Err() != nil {
		return ansi.Truncate("Ollama · stopping download…", width, "…")
	}
	return ansi.Truncate("Ollama · "+p.status+" · "+p.filter.Text(p.model)+" · /ollama cancel", width, "…")
}

func (a *App) cancelOllamaPull() bool {
	if a.ollamaPull == nil {
		return false
	}
	a.ollamaPull.cancel()
	return true
}

func (a *App) handlePullFrame(msg ollamaPullMsg) (tea.Model, tea.Cmd) {
	p := a.ollamaPull
	if p == nil || p != msg.owner {
		return a, nil
	}
	f := msg.frame
	switch {
	case f.Status == "success" && f.Err == "":
		a.conversation.AppendSystem(p.filter.Text("ollama: pulled " + p.model))
	case errors.Is(p.ctx.Err(), context.Canceled):
		a.conversation.AppendSystem("ollama: download request cancelled · check /ollama models for installed tags")
	case errors.Is(p.ctx.Err(), context.DeadlineExceeded):
		a.conversation.AppendSystem("ollama: download timed out · check /ollama models")
	case msg.err != nil:
		a.ollamaError(msg.err)
	case f.Err != "":
		a.ollamaError(errors.New(f.Err))
	default:
		p.status = truncOneLine(p.filter.Text(terminaltext.Clean(f.Status)), 52)
		if f.Total > 0 {
			p.status = fmt.Sprintf("layer %d%% · %s / %s · %s", f.Percent(), humanBytes(max(0, f.Completed)), humanBytes(f.Total), p.status)
		}
		return a, p.next(msg.stream)
	}
	p.cancel()
	a.ollamaPull = nil
	return a, a.invalidateOllamaModels()
}

func (a *App) invalidateOllamaModels() tea.Cmd {
	a.deps.Registry.InvalidateCachedModels("ollama")
	if a.picker.Visible() && a.picker.ID() == "model" && a.modelPickerProvider == "ollama" {
		var cmd tea.Cmd
		a.picker, cmd = a.picker.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
		return cmd
	}
	return nil
}

type ollamaRemoval struct {
	op            *ollama.Provider
	session, name string
	expected      ollama.InstalledModel
	expires       time.Time
	busy          bool
}

type ollamaRemovalMsg struct {
	owner    *ollamaRemoval
	found    ollama.InstalledModel
	deleting bool
	err      error
}

func ollamaModelInUse(reg *provider.Registry, mgr *jobs.Manager, name string) bool {
	if prov, model := reg.Active(); prov != nil && prov.Slug() == "ollama" && ollama.SameModel(model, name) {
		return true
	}
	if mgr != nil {
		for _, job := range mgr.List() {
			if !job.State.IsTerminal() && job.Provider == "ollama" && ollama.SameModel(job.Model, name) {
				return true
			}
		}
	}
	return false
}

func (a *App) removeOllama(op *ollama.Provider, name string, confirm bool) tea.Cmd {
	p := a.ollamaRemoval
	reg, sessions, mgr := a.deps.Registry, a.deps.Sessions, a.jobs
	cur := sessions.Current()
	switch {
	case cur == nil || a.ollamaPull != nil || p != nil && p.busy:
		a.conversation.AppendSystem("ollama: removal needs an active chat with no pending model management request")
		return nil
	case ollamaModelInUse(reg, mgr, name):
		a.ollamaRemoval = nil
		a.conversation.AppendSystem("ollama: switch away from this model and finish its active jobs before removal")
		return nil
	case confirm:
		if p == nil || p.op != op || p.session != cur.ID || p.name != name || !time.Now().Before(p.expires) {
			a.ollamaRemoval = nil
			a.conversation.AppendSystem("ollama: preview this removal first with /ollama remove <model>")
			return nil
		}
	default:
		p = &ollamaRemoval{op: op, session: cur.ID, name: name}
		a.ollamaRemoval = p
	}
	p.busy = true
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		msg := ollamaRemovalMsg{owner: p, deleting: confirm}
		if confirm {
			msg.err = op.RemoveModel(ctx, p.expected, func() error {
				// The tags request can take seconds. Check ownership again
				// using only concurrency-safe references before issuing DELETE.
				current := sessions.Current()
				registered, _ := reg.Get("ollama")
				if registered != op || current == nil || current.ID != p.session ||
					!time.Now().Before(p.expires) || ollamaModelInUse(reg, mgr, name) {
					return errors.New("removal cancelled, model in use or confirmation changed")
				}
				return nil
			})
		} else {
			msg.found, msg.err = op.InspectRemoval(ctx, name)
		}
		return msg
	}
}

func (a *App) handleRemovalResult(msg ollamaRemovalMsg) (tea.Model, tea.Cmd) {
	p := a.ollamaRemoval
	if p == nil || p != msg.owner {
		return a, nil
	}
	a.ollamaRemoval = nil
	var refresh tea.Cmd
	if msg.deleting {
		refresh = a.invalidateOllamaModels()
	}
	cur := a.deps.Sessions.Current()
	op, _ := a.ollamaProvider()
	if cur == nil || cur.ID != p.session || op != p.op {
		if msg.deleting {
			if msg.err != nil {
				a.conversation.AppendSystem("ollama: previous removal failed or was cancelled · check installed models on the original host")
			} else {
				a.conversation.AppendSystem("ollama: previous removal completed on the original host")
			}
		}
		return a, refresh
	}
	if msg.err != nil {
		a.ollamaError(msg.err)
		return a, refresh
	}
	filter := a.deps.Config.OutputFilter()
	if msg.deleting {
		a.conversation.AppendSystem(filter.Text("ollama: removed " + p.expected.Name + " · saved defaults unchanged"))
		return a, refresh
	}
	p.busy = false
	p.expected, p.expires = msg.found, time.Now().Add(5*time.Minute)
	a.ollamaRemoval = p
	preview := fmt.Sprintf("Remove %q (%s) from %s? Digest %q. This affects all clients of that host. Confirm within five minutes with /ollama remove %s --yes",
		msg.found.Name, humanBytes(msg.found.Size), op.HostLabel(), msg.found.Digest, p.name)
	a.conversation.AppendSystem(filter.Text(terminaltext.Clean(preview)))
	return a, nil
}
