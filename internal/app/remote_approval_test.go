package app

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/mcp"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/ui/components/approval"
)

type remoteApprovalFixture struct{ approverTestTool }

func (remoteApprovalFixture) Name() string           { return "example__lookup" }
func (remoteApprovalFixture) ServerName() string     { return "example" }
func (remoteApprovalFixture) RemoteOrigin() string   { return "https://example.invalid:443" }
func (remoteApprovalFixture) RemoteToolName() string { return "lookup" }

func TestHTTPApprovalRememberResetAndTrust(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	tool := remoteApprovalFixture{}
	a.deps.Tools.Register(tool)
	req := approvalReq("call")
	req.Tool, req.ToolCall.Name = tool, tool.Name()
	req.ToolCall.Arguments = `{"path":"file.txt"}`
	p := permissions.DefaultPolicy().WithProfile(permissions.ProfileFull).WithRule("mcp:*", permissions.DecisionAllow)
	a.setSessionPermissionPolicy(p)
	a.approver.SetTrust(true)
	decisions := make(chan agent.ApprovalDecision, 1)
	ctx := t.Context()
	go func() { decisions <- a.approver.Approve(ctx, req) }()
	next := waitPendingApproval(t, a.approver)
	a.approvalID = next.id
	a.approval.Resize(100, 28)
	a.approval.Show(req.Tool, req.ToolCall)
	a.approval.SetRequestID(next.id)
	require.Contains(t, a.approval.View(), tool.RemoteOrigin())
	require.Contains(t, a.approval.View(), "file.txt")
	require.False(t, a.approver.ResolveActiveByPolicy(next.id))
	_, cmd := a.approval.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	a.resolveApprovalResult(cmd().(approval.ResultMsg))
	require.True(t, waitDecision(t, decisions).Approved)
	require.Equal(t, permissions.DecisionAllow, a.approver.policyDecision(req, true).Decision)
	a.handlePermissionsCommand(nil)
	convContains(t, a, tool.RemoteOrigin())
	current := a.currentPermissionPolicy()
	target := permissions.RemoteTargetFor(tool)
	check := permissions.Request{Remote: target, ToolName: tool.Name(), RequiresApproval: true}
	require.Equal(t, permissions.DecisionDeny, current.WithRule("mcp:*", permissions.DecisionDeny).Decide(check).Decision)
	for _, field := range []string{"server", "origin", "name", "alias"} {
		other := check
		switch field {
		case "server":
			other.Remote.Server = "another"
		case "origin":
			other.Remote.Origin = "https://other.invalid:443"
		case "name":
			other.Remote.Name = "other"
		case "alias":
			other.ToolName = "example__other"
		}
		require.Equal(t, permissions.DecisionAsk, current.Decide(other).Decision, field)
	}
	a.handlePermissionsCommand([]string{"reset"})
	require.Equal(t, permissions.DecisionAsk, a.approver.policyDecision(req, true).Decision)
	require.Equal(t, permissions.DecisionDeny, current.WithProfile(permissions.ProfileSafe).Decide(check).Decision)
}

func TestHTTPStatusHasOriginAndNoLocalLog(t *testing.T) {
	r := mcp.StartupReport{Name: "example", Status: "exited", Remote: true, RemoteOrigin: "https://example.invalid:443"}
	out, ok := renderMCPStatus(r.Name, []mcp.StartupReport{r}, nil)
	require.True(t, ok)
	require.Contains(t, out, r.RemoteOrigin)
	require.Contains(t, out, "/mcp restart example")
	require.NotContains(t, out, "/mcp logs")
}
