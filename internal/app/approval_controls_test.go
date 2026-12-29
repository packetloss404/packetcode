package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

func TestApprovalPagingThroughAppPreservesDraftAndIdentity(t *testing.T) {
	a := newTestApp(t).app
	a.Update(tea.WindowSizeMsg{Width: 30, Height: 9})
	draft := strings.Repeat("draft line\n", 8)
	a.input.SetValue(draft)
	a.conversation.AppendAgentText("model", "fake", strings.Repeat("pending text\n", 18))
	req := approvalReq("example")
	req.ToolCall.Arguments = `{"detail":"FIRST` + strings.Repeat("a", 1100) + `LAST"}`
	req.Params = json.RawMessage(req.ToolCall.Arguments)
	decisions := make(chan agent.ApprovalDecision, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { decisions <- a.approver.PromptApproval(ctx, req) }()
	testwait.For(t, time.Second, "approval held behind the draft", func() bool {
		a.showPendingApproval()
		return a.approvalsWaiting == 1
	})
	require.LessOrEqual(t, lipgloss.Width(a.View()), 30)
	a.Update(tea.KeyMsg{Type: tea.KeyTab})
	id := a.approvalID
	require.NotZero(t, id)
	view := a.View()
	require.Contains(t, view, "FIRST")
	require.Contains(t, view, "3. Reject")
	require.NotContains(t, view, "pending text")
	require.LessOrEqual(t, lipgloss.Height(view), 9)
	require.LessOrEqual(t, lipgloss.Width(view), 30)
	for _, key := range []tea.KeyType{tea.KeyPgDown, tea.KeyCtrlD, tea.KeyCtrlU, tea.KeyPgUp, tea.KeyEnd} {
		_, cmd := a.Update(tea.KeyMsg{Type: key})
		require.Nil(t, cmd)
		require.NotEqual(t, view, a.View())
		view = a.View()
		require.Equal(t, id, a.approvalID)
		require.Equal(t, draft, a.input.Value())
	}
	a.Update(tea.WindowSizeMsg{Width: 84, Height: 18})
	require.Contains(t, a.View(), "LAST")
	require.LessOrEqual(t, lipgloss.Height(a.View()), 18)
	a.Update(tea.KeyMsg{Type: tea.KeyHome})
	require.Contains(t, a.View(), "FIRST")
	_, cmd := a.Update(tea.KeyMsg{Type: tea.KeyEsc})
	require.NotNil(t, cmd)
	a.Update(cmd())
	require.False(t, waitDecision(t, decisions).Approved)
	require.Equal(t, draft, a.input.Value())
	require.False(t, a.approval.Visible())
}

func TestPermissionsExplainUsesLiteralCommandAndLivePolicy(t *testing.T) {
	const exact = "  git  status\t'private-value and  spaces'  \n  echo \"quoted\"  "
	normal := permissions.DefaultPolicy()
	denyPush := normal.WithCommandPrefixRule([]string{"git", "push"}, permissions.DecisionDeny).
		WithRule("execute_command", permissions.DecisionAllow)
	exactOnly := normal.WithCommandRule(exact, permissions.DecisionAllow)
	for _, tc := range []struct {
		name, command, decision, reason string
		policy                          *permissions.Policy
	}{
		{"verbatim", exact, "allow", "exact command", exactOnly},
		{"trailing whitespace", strings.TrimRight(exact, " "), "ask", "ask profile", exactOnly},
		{"leading whitespace", strings.TrimLeft(exact, " "), "ask", "ask profile", exactOnly},
		{"quoted whitespace", strings.Replace(exact, "and  spaces", "and spaces", 1), "ask", "ask profile", exactOnly},
		{"background grant", exact, "ask", "ask profile", normal.WithShellRule(exact, permissions.DecisionAllow, true)},
		{"compound deny", "echo private-value && git push origin main", "deny", "deny floor", denyPush},
		{"multiline deny", "echo private-value\ngit push origin main", "deny", "command prefix", denyPush},
		{"indeterminate deny", "sh -c 'deploy private-value'", "ask", "deny floor may apply", denyPush},
		{"allow prefix", "git status -s", "allow", "command prefix", normal.WithCommandPrefixRule([]string{"git", "status"}, permissions.DecisionAllow)},
		{"compound ask in auto", "echo private-value && git status", "ask", "command prefix", normal.WithProfile(permissions.ProfileAuto).WithCommandPrefixRule([]string{"git", "status"}, permissions.DecisionAsk)},
		{"compound never widens allow", "git status; echo private-value", "ask", "ask profile", normal.WithCommandPrefixRule([]string{"git", "status"}, permissions.DecisionAllow)},
		{"safe profile", "git status", "deny", "safe profile", exactOnly.WithProfile(permissions.ProfileSafe)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp(t).app
			a.setPermissionPolicy(tc.policy)
			rules := tc.policy.Rules()
			_, cmd := a.updateInner(input.SubmitMsg{Text: "\t/permissions \texplain   execute_command " + tc.command})
			require.Nil(t, cmd)
			require.Same(t, tc.policy, a.currentPermissionPolicy())
			require.Equal(t, rules, tc.policy.Rules())
			require.Empty(t, a.promptHistory)
			require.False(t, a.streaming)
			convContains(t, a, "execute_command -> "+tc.decision)
			convContains(t, a, tc.reason)
			convContains(t, a, "foreground")
			require.NotContains(t, convText(a), "private-value")
		})
	}
}

func TestPermissionsExplainToolOnlyAndInvalidRequests(t *testing.T) {
	for _, tc := range []struct{ body, expected string }{
		{"execute_command", "command rules not checked"},
		{"read_file", "read_file -> allow"},
		{"", "usage: /permissions explain"},
		{"write_file private-value", "usage: /permissions explain"},
	} {
		a := newTestApp(t).app
		a.updateInner(input.SubmitMsg{Text: "/permissions explain " + tc.body})
		convContains(t, a, tc.expected)
		require.NotContains(t, convText(a), "private-value")
	}
}
