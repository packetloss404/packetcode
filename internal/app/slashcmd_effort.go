package app

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/provider"
)

func (a *App) handleEffortCommand(args []string) (tea.Model, tea.Cmd) {
	prov, modelID := a.deps.Registry.Active()
	if prov == nil {
		a.conversation.AppendSystem("effort: no active provider")
		return a, nil
	}
	controller, ok := prov.(provider.ReasoningEffortController)
	if !ok {
		a.conversation.AppendSystem(fmt.Sprintf("effort: %s does not expose reasoning controls", prov.Name()))
		return a, nil
	}
	options := controller.ReasoningEfforts(modelID)
	if len(options) == 0 {
		a.conversation.AppendSystem("effort: the active model does not expose reasoning controls")
		return a, nil
	}
	ids := make([]string, 0, len(options))
	for _, option := range options {
		ids = append(ids, option.ID)
	}
	if len(args) == 0 {
		value := controller.ReasoningEffort(modelID)
		if s := a.deps.Sessions.Current(); s != nil && a.agent != nil {
			if effort := a.agent.Generation(s.ID, prov, modelID).Effort; effort != "" {
				value = effort + " (this chat)"
			}
		}
		a.conversation.AppendSystem(fmt.Sprintf("effort: %s · available: %s · reset with /effort default",
			value, strings.Join(ids, ", ")))
		return a, nil
	}
	if len(args) != 1 {
		a.conversation.AppendSystem("effort: usage: /effort [default|" + strings.Join(ids, "|") + "]")
		return a, nil
	}
	if a.streaming {
		a.conversation.AppendSystem("effort: wait for the active turn to finish or press Ctrl+C")
		return a, nil
	}

	effort := strings.ToLower(strings.TrimSpace(args[0]))
	if err := controller.SetReasoningEffort(modelID, effort); err != nil {
		a.conversation.AppendSystem("effort: " + err.Error())
		return a, nil
	}
	if s := a.deps.Sessions.Current(); s != nil && a.agent != nil {
		current := a.agent.Generation(s.ID, prov, modelID)
		current.Effort = ""
		a.agent.SetGeneration(s.ID, prov, modelID, current)
	}
	if effort == "default" || effort == "auto" {
		effort = ""
	}
	if a.deps.Config != nil {
		if err := a.deps.Config.SetProviderReasoningEffort(prov.Slug(), effort); err != nil {
			if a.deps.Config.Providers == nil {
				a.deps.Config.Providers = map[string]config.ProviderConfig{}
			}
			pc := a.deps.Config.Providers[prov.Slug()]
			pc.ReasoningEffort = effort
			a.deps.Config.Providers[prov.Slug()] = pc
			a.refreshTopBar()
			a.conversation.AppendSystem("effort: active for this session; could not persist: " + err.Error())
		}
	}
	a.refreshTopBar()
	a.conversation.AppendSystem("reasoning effort: " + controller.ReasoningEffort(modelID))
	return a, nil
}
