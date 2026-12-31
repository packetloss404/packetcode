package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/diaglog"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

func (a *App) handlePermissionsCommand(args []string, original ...string) (tea.Model, tea.Cmd) {
	if len(args) == 0 {
		status := renderPermissionPolicy(a.currentPermissionPolicy(), a.approver.IsTrusted())
		if a.deps.Tools != nil {
			raw, _ := a.deps.Tools.Get("execute_command")
			if shell, ok := raw.(interface{ SandboxNotice() string }); ok && shell.SandboxNotice() != "" {
				status += "\n" + shell.SandboxNotice() + "\nNative tools, hooks, MCP and other processes are outside this profile."
			}
		}
		a.conversation.AppendSystem(status)
		return a, nil
	}
	switch args[0] {
	case "profiles":
		a.conversation.AppendSystem(renderPermissionProfiles())
		return a, nil
	case "reset":
		if len(args) != 1 {
			a.conversation.AppendSystem("permissions: reset does not take arguments")
			return a, nil
		}
		policy := a.permissionBase
		if policy == nil {
			policy = permissions.DefaultPolicy()
		}
		a.invalidatePlanTurn()
		a.preTrustPolicy = nil
		a.activeSkillGrant = nil
		if a.approver != nil {
			a.approver.SetTrust(false)
		}
		a.setPermissionMode(policy, false, "reset")
		diaglog.L().Info("permission.reset", "mode", a.permissionModeName())
		a.conversation.AppendSystem("permission policy reset to startup configuration; session rules revoked")
		return a, nil
	case "profile", "use":
		if len(args) != 2 {
			a.conversation.AppendSystem("permissions: profile requires one value")
			return a, nil
		}
		profile, err := permissions.ParseProfile(args[1])
		if err != nil {
			a.conversation.AppendSystem("permissions: " + err.Error())
			return a, nil
		}
		base := a.sessionPermissionPolicy()
		if profile == permissions.ProfileFull {
			restore := base
			if a.planMode {
				restore = restore.WithProfile(a.planPrevProfile)
			}
			if restore.Profile() != permissions.ProfileFull {
				a.preTrustPolicy = restore
			}
			base = restore
		} else {
			a.preTrustPolicy = nil
		}
		a.invalidatePlanTurn()
		policy := base.WithProfile(profile)
		a.setPermissionMode(policy, false, "profile")
		a.conversation.AppendSystem("permission profile: " + permissions.ProfileConfigName(profile) + " (session)")
		return a, nil
	case "explain":
		var command string
		if len(args) > 2 && args[1] == "execute_command" && len(original) > 0 {
			command = permissionCommandText(original[0])
		}
		if len(args) != 2 && strings.TrimSpace(command) == "" {
			a.conversation.AppendSystem("usage: /permissions explain <tool> or /permissions explain execute_command <command>")
			return a, nil
		}
		a.conversation.AppendSystem(a.explainPermission(args[1], command))
		return a, nil
	case "rule":
		if len(args) != 3 {
			a.conversation.AppendSystem("permissions: rule requires <tool|pattern> <ask|allow|deny>")
			return a, nil
		}
		action, err := permissions.ParseAction(args[2])
		if err != nil {
			a.conversation.AppendSystem("permissions: " + err.Error())
			return a, nil
		}
		base := a.sessionPermissionPolicy()
		add := func(p *permissions.Policy) *permissions.Policy { return p.WithRule(args[1], action) }
		if action == permissions.DecisionAsk {
			a.revokeSkillGrants(args[1])
		}
		a.updateTrustRestore(base, add)
		a.setSessionPermissionPolicy(add(base))
		diaglog.L().Info("permission.rule", "tool", diaglog.PermissionTool(args[1]), "action", string(action))
		a.conversation.AppendSystem(fmt.Sprintf("permission rule: %s = %s (session)", args[1], action))
		return a, nil
	default:
		a.conversation.AppendSystem(fmt.Sprintf("permissions: unknown subcommand %q (want profiles, profile, use, explain, rule, or reset)", args[0]))
		return a, nil
	}
}

func (a *App) currentPermissionPolicy() *permissions.Policy {
	if a.permissionPolicy != nil {
		return a.permissionPolicy
	}
	if a.approver != nil && a.approver.PermissionPolicy() != nil {
		return a.approver.PermissionPolicy()
	}
	return permissions.DefaultPolicy()
}

func (a *App) setPermissionPolicy(policy *permissions.Policy) {
	if policy == nil {
		policy = permissions.DefaultPolicy()
	}
	a.permissionPolicy = policy
	if a.approver != nil {
		a.approver.SetPermissionPolicy(policy)
	}
	if a.agent != nil {
		a.agent.SetPolicy(policy)
	}
	if a.jobs != nil {
		// A background job can outlive this turn. Its initial policy must not
		// capture a foreground skill's temporary pre-approval.
		a.jobs.SetPermissionPolicy(a.sessionPermissionPolicy())
	}
	a.refreshTopBar()
}

func renderPermissionPolicy(policy *permissions.Policy, trust bool) string {
	lines := []string{"Permission policy"}
	if policy == nil {
		policy = permissions.DefaultPolicy()
	}
	lines = append(lines, policy.SummaryLines()...)
	trustState := "off"
	if trust {
		trustState = "on"
	}
	lines = append(lines, "trust_mode: "+trustState)
	return strings.Join(lines, "\n")
}

func renderPermissionProfiles() string {
	lines := []string{"Permission profiles"}
	for _, profile := range permissions.Profiles() {
		lines = append(lines, fmt.Sprintf("%s: %s", permissions.ProfileConfigName(profile), permissions.ProfileSummary(profile)))
	}
	return strings.Join(lines, "\n")
}

// Exact command rules are byte-sensitive. Consume just one separator after
// the tool name. Everything else, including trailing spaces, is shell text.
func permissionCommandText(text string) string {
	for _, field := range []string{"/permissions", "explain", "execute_command"} {
		tail, ok := strings.CutPrefix(strings.TrimLeftFunc(text, unicode.IsSpace), field)
		r, size := utf8.DecodeRuneInString(tail)
		if !ok || !unicode.IsSpace(r) {
			return ""
		}
		text = tail[size:]
	}
	return text
}

func (a *App) explainPermission(toolName, command string) string {
	requiresApproval := true
	var remote permissions.RemoteTarget
	if a.deps.Tools != nil {
		if tool, ok := a.deps.Tools.Get(toolName); ok {
			requiresApproval = tool.RequiresApproval()
			remote = permissions.RemoteTargetFor(tool)
		}
	}
	req := permissions.Request{
		Remote:           remote,
		ToolName:         toolName,
		RequiresApproval: requiresApproval,
	}
	if command != "" {
		req.Params, _ = json.Marshal(map[string]string{"command": command})
	}
	result := a.currentPermissionPolicy().Decide(req)
	// Do not echo a shell program or remembered command into scrollback.
	reason := result.Reason
	if rule := result.Rule; rule != nil {
		if rule.DenyFloor {
			if result.Decision == permissions.DecisionAsk {
				reason = "deny floor may apply, approval required"
			} else {
				reason += ", deny floor"
			}
		}
		if rule.Command != "" {
			reason += ", exact command"
		}
		if kind := rule.CommandPatternKind(); kind != "" {
			reason += ", command " + kind
		}
		if len(rule.CommandPrefix) != 0 {
			reason += ", command prefix"
		}
	}
	if toolName == "execute_command" {
		if command == "" {
			reason += ", tool only, command rules not checked"
		} else {
			reason += ", foreground"
		}
	}
	return terminaltext.Clean(fmt.Sprintf("permission explain: %s -> %s (%s)", toolName, result.Decision, reason))
}
