package app

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/subq"
	"github.com/packetcode/packetcode/internal/ui/components/picker"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

type modelOptions struct {
	parent         picker.Model
	session, model string
	prov           provider.Provider
}

func generationChoices(prov provider.Provider, model string, current agent.Generation) []picker.Item {
	var choices []picker.Item
	add := func(label, detail string, opts agent.Generation) {
		item := picker.Item{ID: label, Label: terminaltext.Clean(label), Detail: terminaltext.Clean(detail), Extra: opts}
		if opts == current {
			item.Marker = "●"
		}
		choices = append(choices, item)
	}
	if c, ok := prov.(provider.ReasoningEffortController); ok {
		if levels := c.ReasoningEfforts(model); len(levels) > 0 {
			opts := current
			opts.Effort = ""
			add("Effort · inherit", "Provider setting · "+c.ReasoningEffort(model), opts)
			for _, level := range levels {
				if level.ID != "" {
					opts.Effort = level.ID
					add("Effort · "+level.ID, level.Description, opts)
				}
			}
		}
	}
	if c, ok := prov.(provider.OutputLimiter); ok {
		limit := c.OutputTokenLimit(model)
		if limit > 0 {
			opts := current
			opts.MaxTokens = 0
			add("Output · inherit", "Use the provider and configuration defaults", opts)
			for _, n := range []int{1024, 4096, 8192, 16384, 32768, 65536} {
				if n >= limit {
					break
				}
				if _, savant := prov.(*subq.Provider); savant && n < 16384 {
					continue
				}
				opts.MaxTokens = n
				add(fmt.Sprintf("Output · %d tokens", n), "Per response, subject to available context", opts)
			}
		}
	}
	return choices
}

func (a *App) openModelOptions() {
	p, _ := a.deps.Registry.Active()
	s := a.deps.Sessions.Current()
	model := a.picker.CursorID()
	if s == nil || p == nil || p.Slug() != a.modelPickerProvider || model == "" || a.agent == nil {
		return
	}
	if a.streaming {
		a.picker.SetHelp("Wait for this turn to finish before editing options")
		return
	}
	items := generationChoices(p, model, a.agent.Generation(s.ID, p, model))
	if len(items) == 0 {
		a.picker.SetHelp("No options for this model · Ctrl+R refresh")
		return
	}
	a.picker.Hide()
	a.modelOptions = &modelOptions{a.picker, s.ID, model, p}
	a.picker = picker.New("model-options", "Model options · this chat only")
	a.picker.SetSubtitle(terminaltext.Clean(p.Name() + " · " + model))
	a.picker.SetHelp("Enter apply · Esc back · no change to defaults")
	a.picker.SetItems(items)
	a.picker.Resize(a.width, a.height)
	a.picker.Open(nil)
}

func (a *App) closeModelOptions(item picker.Item) tea.Cmd {
	target := a.modelOptions
	a.modelOptions = nil
	if target == nil {
		return nil
	}
	p, _ := a.deps.Registry.Active()
	s := a.deps.Sessions.Current()
	if s == nil || s.ID != target.session || p != target.prov {
		return nil
	}
	a.picker = target.parent
	a.picker.Resize(a.width, a.height)
	a.picker.ReturnToList()
	if opts, ok := item.Extra.(agent.Generation); ok {
		if a.streaming || !a.agent.SetGeneration(s.ID, p, target.model, opts) {
			a.conversation.AppendSystem("Model options changed or a turn started. Reopen the options to retry.")
		} else {
			a.conversation.AppendSystem(terminaltext.Clean(target.model + " · " + item.Label + " · this chat only"))
			a.refreshTopBar()
		}
	}
	// Hiding the parent invalidated its loader and refresh timer.
	var cmd tea.Cmd
	a.picker, cmd = a.picker.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	return cmd
}
