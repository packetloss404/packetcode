package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/diaglog"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
)

func permissionLog(t *testing.T) func() []map[string]any {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	require.NoError(t, diaglog.Init(path))
	t.Cleanup(diaglog.Close)
	return func() []map[string]any {
		t.Helper()
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "sensitive")
		var events []map[string]any
		for line := range strings.Lines(string(raw)) {
			var event map[string]any
			require.NoError(t, json.Unmarshal([]byte(line), &event))
			events = append(events, event)
		}
		return events
	}
}

func TestPermissionAuditTracksEffectiveModeAndRuleChanges(t *testing.T) {
	a := newTestApp(t).app
	log := permissionLog(t)
	a.streaming = true
	a.handleKey(tea.KeyMsg{Type: tea.KeyShiftTab})
	a.streaming = false
	a.handlePlanCommand([]string{"on"})
	a.handlePermissionsCommand([]string{"profile", "read-only"})
	a.handleTrustCommand([]string{"on"})
	a.handleTrustCommand([]string{"off"})
	a.handlePermissionsCommand([]string{"rule", "sensitive-pattern*", "ask"})
	a.handlePermissionsCommand([]string{"reset"})
	a.handlePermissionsCommand([]string{"profile", "ask"}) // no mode change
	a.handlePermissionsCommand([]string{"profile", "sensitive-invalid"})
	a.handleTrustCommand(nil)

	events := log()
	require.Len(t, events, 8)
	for i, want := range []struct{ from, to, source string }{
		{"ask", "accept_edits", "cycle"}, {"accept_edits", "plan", "plan"},
		{"plan", "read_only", "profile"}, {"read_only", "bypass", "trust"},
		{"bypass", "read_only", "trust"},
	} {
		require.Equal(t, "permission.mode", events[i]["msg"])
		require.Equal(t, want.from, events[i]["from"])
		require.Equal(t, want.to, events[i]["to"])
		require.Equal(t, want.source, events[i]["source"])
		require.Equal(t, i == 0, events[i]["streaming"])
	}
	require.Equal(t, "permission.rule", events[5]["msg"])
	require.Equal(t, "other", events[5]["tool"])
	require.Equal(t, "ask", events[5]["action"])
	require.Equal(t, "permission.mode", events[6]["msg"])
	require.Equal(t, "reset", events[6]["source"])
	require.Equal(t, "ask", events[6]["to"])
	require.Equal(t, "permission.reset", events[7]["msg"])
}

func TestPlanAndBypassKeepManualRestrictionsInEitherExitOrder(t *testing.T) {
	for _, first := range []string{"trust", "plan"} {
		t.Run(first, func(t *testing.T) {
			a, err := New(newTestApp(t).app.deps)
			require.NoError(t, err)
			require.Equal(t, modeAuto, a.currentPermMode())
			a.applyPermMode(modeNormal)
			a.handleTrustCommand([]string{"on"})
			a.handlePlanCommand([]string{"on"})
			a.handlePermissionsCommand([]string{"rule", "write_file", "deny"})
			if first == "trust" {
				a.handleTrustCommand([]string{"off"})
				require.Equal(t, modePlan, a.currentPermMode())
				require.Equal(t, permissions.ProfileSafe, a.currentPermissionPolicy().Profile())
				a.handlePlanCommand([]string{"off"})
			} else {
				a.handlePlanCommand([]string{"off"})
				require.Equal(t, modeBypass, a.currentPermMode())
				a.handleTrustCommand([]string{"off"})
			}
			require.Equal(t, modeNormal, a.currentPermMode())
			require.False(t, a.approver.IsTrusted())
			req := permissions.Request{ToolName: "write_file", RequiresApproval: true}
			require.Equal(t, permissions.DecisionDeny, a.currentPermissionPolicy().Decide(req).Decision)
		})
	}
}

func TestPermissionAuditRecordsOnlyInstalledGrants(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	log := permissionLog(t)
	// Exercise the displayed request and the async reply, including an
	// answer for a request whose caller has already stopped waiting.
	for _, action := range []string{"1", "3", "cancel", "2"} {
		ctx, cancel := context.WithCancel(t.Context())
		req := approvalReq("sensitive-id")
		req.Tool = tools.NewExecuteCommandTool(r.tmp)
		req.ToolCall.Name = "execute_command"
		req.ToolCall.Arguments = `{"command":"echo sensitive-token","background":true,"cwd":"sensitive-dir"}`
		req.Params = json.RawMessage(req.ToolCall.Arguments)
		ch := make(chan agent.ApprovalDecision, 1)
		go func() { ch <- a.approver.Approve(ctx, req) }()
		showApprovalWhenPending(t, a)
		if action == "cancel" {
			msg := approvalResult(t, a, "2")
			cancel()
			require.False(t, waitDecision(t, ch).Approved)
			a.resolveApprovalResult(msg)
			continue
		}
		msg := approvalResult(t, a, action)
		a.resolveApprovalResult(msg)
		require.Equal(t, action != "3", waitDecision(t, ch).Approved)
		cancel()
	}
	a.rememberApproval(provider.ToolCall{Name: "execute_command", Arguments: "bad sensitive data"})
	a.rememberRemoteApproval("sensitive-alias", permissions.RemoteTarget{})
	decision := askFromJob(a, t.Context(), "sensitive-job", "sensitive-call")
	showApprovalWhenPending(t, a)
	a.resolveApprovalResult(approvalResult(t, a, "2"))
	require.True(t, waitDecision(t, decision).Approved)
	a.rememberRemoteApproval("sensitive-alias", permissions.RemoteTarget{
		Origin: "https://sensitive.example", Server: "sensitive-server", Name: "sensitive-name",
	})
	events := log()
	require.Len(t, events, 3)
	for i, scope := range []string{"exact_command", "tool", "remote_mcp"} {
		require.Equal(t, "approval.remembered", events[i]["msg"])
		require.Equal(t, scope, events[i]["scope"])
		require.Equal(t, i == 1, events[i]["from_job"])
		require.Equal(t, i == 0, events[i]["background_shell"])
	}
	require.Equal(t, "execute_command", events[0]["tool"])
	require.NotZero(t, events[0]["request"])
	require.Equal(t, "other", events[1]["tool"])
}
