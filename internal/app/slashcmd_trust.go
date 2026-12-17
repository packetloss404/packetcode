package app

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/diaglog"
	"github.com/packetcode/packetcode/internal/permissions"
)

// handleTrustCommand toggles or reports the session's trust mode. With
// trust mode on, destructive tool calls auto-approve; with it off, the
// approval modal is raised. Escalation in either direction is immediate
// — the user is only ever mutating their own session's behaviour.
func (a *App) handleTrustCommand(args []string) (tea.Model, tea.Cmd) {
	set, value, err := parseTrustArgs(args)
	if err != nil {
		a.conversation.AppendSystem("trust: " + err.Error())
		return a, nil
	}
	if !set {
		state := "off"
		if a.sessionPermissionPolicy().Profile() == permissions.ProfileFull {
			state = "on"
		}
		a.conversation.AppendSystem("trust mode: " + state)
		return a, nil
	}
	if value {
		restore := a.sessionPermissionPolicy()
		if a.planMode {
			restore = restore.WithProfile(a.planPrevProfile)
			a.invalidatePlanTurn()
		}
		if restore.Profile() != permissions.ProfileFull {
			a.preTrustPolicy = restore
		}
		a.approver.SetTrust(false)
		a.setPermissionMode(restore.WithProfile(permissions.ProfileFull), false, "trust")
		a.conversation.AppendSystem("trust mode enabled — bypass active. Permission rules and remote MCP consent still apply.")
	} else {
		// Plan can suspend Bypass. Revoking it must neither lift the
		// read-only boundary now nor re-enable Bypass when the plan ends.
		if a.planMode && a.planPrevProfile == permissions.ProfileFull {
			a.planPrevProfile = a.trustOffPolicy().Profile()
			a.preTrustPolicy = nil
			a.approver.SetTrust(false)
			diaglog.L().Info("permission.plan_restore", "from", "bypass", "to", permissions.ProfileConfigName(a.planPrevProfile))
			a.conversation.AppendSystem("trust mode disabled — Plan remains read-only. /plan off will restore " + permissions.ProfileConfigName(a.planPrevProfile) + ".")
			return a, nil
		}
		if a.sessionPermissionPolicy().Profile() != permissions.ProfileFull && !a.approver.IsTrusted() && a.preTrustPolicy == nil {
			a.conversation.AppendSystem("trust mode already disabled")
			return a, nil
		}
		a.approver.SetTrust(false)
		restore := a.trustOffPolicy()
		a.preTrustPolicy = nil
		a.setPermissionMode(restore, false, "trust")
		a.conversation.AppendSystem("trust mode disabled — restored permission profile: " + permissions.ProfileConfigName(restore.Profile()))
	}
	return a, nil
}

// Keep rules added during Bypass even if Plan has temporarily replaced
// its profile. Either exit order must restore the same policy and rules.
func (a *App) updateTrustRestore(base *permissions.Policy, add func(*permissions.Policy) *permissions.Policy) {
	if base.Profile() == permissions.ProfileFull || (a.planMode && a.planPrevProfile == permissions.ProfileFull) {
		a.preTrustPolicy = add(a.trustOffPolicy())
	} else {
		a.preTrustPolicy = nil
	}
}

func (a *App) trustOffPolicy() *permissions.Policy {
	restore := a.preTrustPolicy
	if restore == nil {
		restore = a.permissionBase
	}
	if restore == nil {
		restore = a.sessionPermissionPolicy().WithProfile(permissions.ProfileAsk)
	}
	if restore.Profile() == permissions.ProfileFull {
		restore = restore.WithProfile(permissions.ProfileAsk)
	}
	return restore
}
