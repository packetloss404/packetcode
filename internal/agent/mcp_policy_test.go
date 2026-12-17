package agent

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
)

type fakeMCPAdapter struct{ recordingTool }

func (*fakeMCPAdapter) ServerName() string { return "server" }

type mcpRequestRecorder struct {
	scriptedProvider
	requests []provider.ChatRequest
}

func (p *mcpRequestRecorder) ChatCompletion(ctx context.Context, req provider.ChatRequest) (<-chan provider.StreamEvent, error) {
	p.requests = append(p.requests, req)
	return p.scriptedProvider.ChatCompletion(ctx, req)
}

func mcpToolTurn(names ...string) *mcpRequestRecorder {
	var calls []provider.StreamEvent
	for i, name := range names {
		calls = append(calls,
			provider.StreamEvent{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: i, ID: fmt.Sprintf("call%d", i), Name: name, ArgumentsDelta: "{}"}},
			provider.StreamEvent{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: i}},
		)
	}
	calls = append(calls, provider.StreamEvent{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 4, OutputTokens: 2}})
	return &mcpRequestRecorder{scriptedProvider: scriptedProvider{turns: [][]provider.StreamEvent{calls, {
		{Type: provider.EventTextDelta, TextDelta: "finished"},
		{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 9, OutputTokens: 4}},
	}}}}
}

func TestMCPPolicyPreflightFollowupAndDispatchAgree(t *testing.T) {
	p := mcpToolTurn("server__a", "server__b", "server__c", "native__name", "unknown")
	allowed := &fakeMCPAdapter{recordingTool{name: "server__a", approval: true}}
	over := &fakeMCPAdapter{recordingTool{name: "server__b", approval: true}}
	hidden := &fakeMCPAdapter{recordingTool{name: "server__c", approval: true}}
	native := &recordingTool{name: "native__name"}
	a, sm, ledger := newAgentRig(t, p, hidden, over, allowed, native)
	a.SetPolicy(permissions.DefaultPolicy().WithProfile(permissions.ProfileFull))
	rows := a.toolRegistry.MCPReport(session.MCPPolicy{})
	require.Len(t, rows, 3)
	require.NoError(t, sm.SetMCPPolicy(session.MCPPolicy{
		Only: true, Names: []string{"server__b", "server__a"}, Budget: rows[0].Tokens,
	}))
	preview, ok := a.PreflightRequest(p, "scripted-model", "hello")
	require.True(t, ok)
	require.Len(t, preview.Tools, 2)
	require.Equal(t, native.Name(), preview.Tools[0].Name)
	require.Equal(t, allowed.Name(), preview.Tools[1].Name)
	require.Equal(t, rows[0].Tokens, a.contextMgr.EstimateRequest("", nil, preview.Tools[1:]).ToolSchemas)
	evs := collect(a.Run(t.Context(), "hello"))
	require.Equal(t, EventDone, evs[len(evs)-1].Type)
	require.Len(t, p.requests, 2)
	for _, req := range p.requests {
		require.Equal(t, preview.Tools, req.Tools)
	}
	require.EqualValues(t, 1, allowed.executed)
	require.EqualValues(t, 1, native.executed)
	require.Zero(t, over.executed)
	require.Zero(t, hidden.executed)
	rejected := []string{}
	for _, ev := range evs {
		if ev.Type == EventToolCallRejected {
			rejected = append(rejected, ev.ToolCall.Name)
			require.Contains(t, ev.Text, "MCP tool unavailable")
		}
	}
	require.Equal(t, []string{"server__b", "server__c"}, rejected)
	cur := sm.Current()
	require.Len(t, cur.Messages, 8)
	for i := range 5 {
		reply := cur.Messages[i+2]
		require.Equal(t, provider.RoleTool, reply.Role)
		require.Equal(t, fmt.Sprintf("call%d", i), reply.ToolCallID)
	}
	require.Contains(t, cur.Messages[6].Content, "unknown tool")
	require.Equal(t, 13, cur.TokenUsage.TotalInput)
	require.Len(t, ledger.Receipts(5), 2)
}

func TestMCPReconnectInvalidatesContinuationCount(t *testing.T) {
	p := &scriptedProvider{}
	adapter := &fakeMCPAdapter{recordingTool{name: "server__read", approval: true}}
	a, sm, _ := newAgentRig(t, p, adapter)
	cur := sm.Current()
	_, previous := a.chatRequest(p, "m", cur)
	data := &turnContent{mcpOffer: previous}
	require.Equal(t, 500, a.continuationTokens(p, "m", cur, 500, data))
	a.toolRegistry.Register(&fakeMCPAdapter{recordingTool{name: "server__read", approval: true}})
	a.toolRegistry.Register(&fakeMCPAdapter{recordingTool{name: "server__more", approval: true}})
	req, _ := a.chatRequest(p, "m", cur)
	estimate := a.contextMgr.EstimateRequest("", req.Messages, req.Tools).Total
	require.NotEqual(t, 500, estimate)
	require.Equal(t, estimate, a.continuationTokens(p, "m", cur, 500, data))
}

func TestMCPPolicyCountsUseSameSnapshotAsTranscript(t *testing.T) {
	p := &scriptedProvider{}
	_, ok := New(Config{}).PreflightRequest(p, "m", "test")
	require.False(t, ok)
	adapter := &fakeMCPAdapter{recordingTool{name: "server__read", approval: true}}
	a, sm, _ := newAgentRig(t, p, adapter)
	require.NoError(t, sm.AddMessage(provider.Message{Role: provider.RoleUser, Content: "snapshot"}))
	require.NoError(t, sm.SetMCPPolicy(session.MCPPolicy{Only: true}))
	snapshot := sm.Current()
	_, err := sm.New(p.Slug(), "m")
	require.NoError(t, err)
	newRequest, ok := a.PreflightRequest(p, "m", "new")
	require.True(t, ok)
	require.Len(t, newRequest.Tools, 1)
	oldRequest, _ := a.chatRequest(p, "m", snapshot)
	require.Empty(t, oldRequest.Tools)
	require.Len(t, oldRequest.Messages, 1)
	require.Equal(t, "snapshot", oldRequest.Messages[0].Content)
	used := a.continuationTokens(p, "m", snapshot, 0, &turnContent{})
	require.Equal(t, a.contextMgr.EstimateRequest("", oldRequest.Messages, nil).Total, used)
}

type mcpApprover struct {
	called int
	run    func()
}

func (a *mcpApprover) Approve(context.Context, ApprovalRequest) ApprovalDecision {
	a.called++
	if a.run != nil {
		a.run()
	}
	return ApprovalDecision{Approved: true}
}

func TestMCPExposureCannotBeBypassed(t *testing.T) {
	for _, tc := range []struct {
		name      string
		policy    session.MCPPolicy
		approvals int
	}{
		{"none", session.MCPPolicy{Only: true}, 0},
		{"budget", session.MCPPolicy{Budget: 1}, 0},
		{"unsupported", session.MCPPolicy{}, 0},
		{"reconnect", session.MCPPolicy{}, 1},
		{"deselect", session.MCPPolicy{}, 1},
		{"denied", session.MCPPolicy{}, 0},
		{"allow", session.MCPPolicy{Only: true, Names: []string{"server__call"}}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adapter := &fakeMCPAdapter{recordingTool{name: "server__call", approval: true}}
			replacement := &fakeMCPAdapter{recordingTool{name: "server__call", approval: true}}
			p := mcpToolTurn(adapter.Name())
			p.disableTools = tc.name == "unsupported"
			a, sm, _ := newAgentRig(t, p, adapter)
			require.NoError(t, sm.SetMCPPolicy(tc.policy))
			approver := &mcpApprover{}
			a.SetApprover(approver)
			var saveErr error
			switch tc.name {
			case "reconnect":
				approver.run = func() { a.toolRegistry.Register(replacement) }
			case "deselect":
				approver.run = func() { saveErr = sm.SetMCPPolicy(session.MCPPolicy{Only: true}) }
			case "denied":
				a.SetPolicy(permissions.DefaultPolicy().WithProfile(permissions.ProfileSafe))
			}
			preview, ok := a.PreflightRequest(p, "scripted-model", "hello")
			require.True(t, ok)
			evs := collect(a.Run(t.Context(), "hello"))
			require.NoError(t, saveErr)
			require.Len(t, p.requests, 2)
			require.Equal(t, preview.Tools, p.requests[0].Tools)
			if tc.name == "none" || tc.name == "budget" || tc.name == "unsupported" {
				require.Empty(t, preview.Tools)
				require.Empty(t, p.requests[1].Tools)
			}
			require.Equal(t, tc.approvals, approver.called)
			require.Zero(t, replacement.executed)
			require.Equal(t, EventDone, evs[len(evs)-1].Type)
			if tc.name == "allow" {
				require.EqualValues(t, 1, adapter.executed)
			} else {
				require.Zero(t, adapter.executed)
				require.Len(t, sm.Current().Messages, 4)
				reason := sm.Current().Messages[2].Content
				if tc.name == "denied" {
					require.Contains(t, reason, "permission denied")
				} else {
					require.Contains(t, reason, "MCP tool unavailable")
				}
			}
		})
	}
}
