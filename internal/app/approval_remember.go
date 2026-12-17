package app

import (
	"encoding/json"
	"strings"

	"github.com/packetcode/packetcode/internal/diaglog"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
)

// rememberApproval installs a session permission rule from the approval
// prompt's "always allow" choice. Shell programs are remembered exactly:
// inferring a prefix can authorize additional commands through shell syntax.
//
// Callers must have confirmed that the decision reached a waiting approver
// envelope (see resolveApprovalResult). A standing rule is authority the user
// granted for a specific request; installing one on behalf of a prompt whose
// job had already gone away grants it for a request nobody made.
func (a *App) rememberApproval(call provider.ToolCall) {
	call.Name = stripJobApprovalPrefix(call.Name)
	if call.Name == "" {
		return
	}
	base := a.sessionPermissionPolicy()
	if call.Name == "execute_command" {
		if command, ok := commandFromArgs(call.Arguments); ok {
			var request struct {
				Background bool `json:"background"`
			}
			if json.Unmarshal([]byte(call.Arguments), &request) != nil {
				return
			}
			allow := func(p *permissions.Policy) *permissions.Policy {
				return p.WithShellRule(command, permissions.DecisionAllow, request.Background)
			}
			a.updateTrustRestore(base, allow)
			a.setSessionPermissionPolicy(allow(base))
			a.logRememberedApproval("exact_command", call.Name, request.Background)
			a.conversation.AppendSystem("Added a session rule for this exact command text, in any working directory. Review with /permissions; revoke all session rules with /permissions reset.")
		}
		return
	}
	allow := func(p *permissions.Policy) *permissions.Policy {
		return p.WithRule(call.Name, permissions.DecisionAllow)
	}
	a.updateTrustRestore(base, allow)
	a.setSessionPermissionPolicy(allow(base))
	a.logRememberedApproval("tool", call.Name, false)
	a.conversation.AppendSystem("Added a session rule for " + call.Name + " with any arguments or paths. Review with /permissions; revoke all session rules with /permissions reset.")
}

func (a *App) rememberRemoteApproval(alias string, target permissions.RemoteTarget) {
	base := a.sessionPermissionPolicy()
	allow := func(p *permissions.Policy) *permissions.Policy {
		return p.WithRemoteApproval(alias, target)
	}
	policy := allow(base)
	if policy == base {
		return // An incomplete target cannot create a grant.
	}
	a.updateTrustRestore(base, allow)
	a.setSessionPermissionPolicy(policy)
	a.logRememberedApproval("remote_mcp", "", false)
	a.conversation.AppendSystem("Allowed " + alias + " at " + target.Origin + " for this chat. Revoke with /permissions reset.")
}

func (a *App) logRememberedApproval(scope, tool string, background bool) {
	diaglog.L().Info("approval.remembered", "request", a.approvalID,
		"mode", a.permissionModeName(), "scope", scope, "tool", diaglog.PermissionTool(tool),
		"from_job", a.approvalOrigin == originBackground, "background_shell", background)
}

func commandFromArgs(args string) (string, bool) {
	var parsed struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(args), &parsed); err != nil || strings.TrimSpace(parsed.Command) == "" {
		return "", false
	}
	return parsed.Command, true
}
