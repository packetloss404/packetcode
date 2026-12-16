package app

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

type captureSideProvider struct {
	*fakeProvider
	got provider.ChatRequest
}

func (p *captureSideProvider) ChatCompletion(ctx context.Context, req provider.ChatRequest) (<-chan provider.StreamEvent, error) {
	p.got = req
	return p.fakeProvider.ChatCompletion(ctx, req)
}

func TestSideQuestionIsolatedDuringTurn(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	p := &captureSideProvider{fakeProvider: r.prov}
	r.reg.Register(p)
	for _, m := range []provider.Message{
		{Role: provider.RoleUser, Content: "earlier message"},
		{Role: provider.RoleAssistant, Content: "prior answer", Reasoning: "private thought"},
		{Role: provider.RoleTool, Content: "tool-output"},
	} {
		require.NoError(t, r.sessions.AddMessage(m))
	}
	before := r.sessions.Current()
	p.turns = [][]provider.StreamEvent{{
		{Type: provider.EventReasoningDelta, TextDelta: "hidden"},
		{Type: provider.EventTextDelta, TextDelta: "side reply"},
		{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 16, OutputTokens: 4}},
	}}
	a.streaming = true
	a.lastAgentText = "main answer"
	_, cmd := a.updateInner(input.SubmitMsg{Text: "/btw is  this separate?"})
	require.NotNil(t, cmd)
	_, duplicate := a.updateInner(input.SubmitMsg{Text: "/btw again"})
	require.Nil(t, duplicate)
	a.updateInner(cmd())
	require.Nil(t, a.side)
	require.True(t, a.streaming)
	require.Empty(t, a.queuedInputs)
	require.Equal(t, "main answer", a.lastAgentText)
	require.Equal(t, before, r.sessions.Current())
	require.Empty(t, p.got.Tools)
	require.NotEqual(t, before.ID, p.got.SessionID)
	require.Len(t, p.got.Messages, 2)
	text := p.got.Messages[1].Content
	require.Contains(t, text, "earlier message")
	require.Contains(t, text, "prior answer")
	require.Contains(t, text, "is  this separate?")
	require.NotContains(t, text, "private thought")
	require.NotContains(t, text, "tool-output")
	convContains(t, a, "side reply")
	convContains(t, a, "16 in")
	require.NotContains(t, convText(a), "hidden")
	in, out := r.tracker.SessionTokens(p.got.SessionID)
	require.Equal(t, 16, in)
	require.Equal(t, 4, out)
	in, out = r.tracker.SessionTokens(before.ID)
	require.Zero(t, in+out)
}

func TestSideQuestionDropsUnsafeOrStaleReply(t *testing.T) {
	for _, action := range []string{"session change", "cancel", "tool", "incomplete"} {
		t.Run(action, func(t *testing.T) {
			r := newTestApp(t)
			a := r.app
			batch := []provider.StreamEvent{{Type: provider.EventTextDelta, TextDelta: "must disappear"}}
			if action == "tool" {
				batch = append(batch, provider.StreamEvent{Type: provider.EventToolCallStart})
			}
			if action != "incomplete" {
				batch = append(batch, provider.StreamEvent{Type: provider.EventDone})
			}
			r.prov.turns = [][]provider.StreamEvent{batch}
			_, cmd := a.handleBTW("test")
			reply := cmd()
			switch action {
			case "cancel":
				a.updateInner(input.SubmitMsg{Text: "/btw --cancel"})
			case "session change":
				_, err := r.sessions.New("fake", "fake-model")
				require.NoError(t, err)
			}
			a.updateInner(reply)
			require.Nil(t, a.side)
			require.NotContains(t, convText(a), "must disappear")
			require.Empty(t, r.sessions.Current().Messages)
		})
	}
}

func TestForkSessionAndPermissionIsolation(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	a.setSessionPermissionPolicy(permissions.DefaultPolicy().WithProfile(permissions.ProfileFull).
		WithRule("write_file", permissions.DecisionAllow).WithRule("execute_command", permissions.DecisionDeny))
	require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleUser, Content: "original"}))
	require.NoError(t, r.sessions.UpdateUsage(provider.Usage{InputTokens: 23}, 1, 1))
	original := r.sessions.Current()
	_, cmd := a.updateInner(input.SubmitMsg{Text: "/fork"})
	require.NotNil(t, cmd)
	a.updateInner(cmd())
	child := r.sessions.Current()
	require.NotEqual(t, original.ID, child.ID, convText(a))
	require.Equal(t, original.Messages, child.Messages)
	require.Zero(t, child.TokenUsage.TotalInput)
	require.Equal(t, permissions.ProfileAsk, a.currentPermissionPolicy().Profile())
	rules := a.currentPermissionPolicy().Rules()
	require.Len(t, rules, 1)
	require.Equal(t, permissions.DecisionDeny, rules[0].Decision)
	require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleUser, Content: "fork only"}))
	_, cmd = a.handleFork([]string{original.ID[:8]})
	require.NotNil(t, cmd)
	a.updateInner(cmd())
	require.Equal(t, original.Messages, r.sessions.Current().Messages)
	originalAgain, err := r.sessions.ReadSnapshot(original.ID)
	require.NoError(t, err)
	require.Equal(t, original, originalAgain)
	a.setSessionPermissionPolicy(permissions.DefaultPolicy().WithProfile(permissions.ProfileFull))
	a.resumeSessionByID(original.ID, "resume")
	require.Equal(t, permissions.ProfileAsk, a.currentPermissionPolicy().Profile())
	a.setSessionPermissionPolicy(permissions.DefaultPolicy().WithProfile(permissions.ProfileFull))
	a.resumeSessionByID(child.ID, "resume")
	require.Equal(t, permissions.ProfileAsk, a.currentPermissionPolicy().Profile())
}

func TestForkWorktreeBoundToCheckout(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	dir := newReviewProject(t, r)
	t.Setenv("PACKETCODE_HOME", r.tmp)
	out, err := exec.Command("git", "-C", dir, "-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "commit", "-qm", "base").CombinedOutput()
	require.NoError(t, err, string(out))
	original := r.sessions.Current()
	a.planMode = true
	_, cmd := a.handleFork([]string{"--worktree"})
	require.Nil(t, cmd)
	a.planMode = false
	_, cmd = a.handleFork([]string{"--worktree"})
	require.NotNil(t, cmd)
	msg := cmd().(forkReady)
	require.NoError(t, msg.err)
	a.updateInner(msg)
	require.Equal(t, original, r.sessions.Current())
	summaries, err := r.sessions.List()
	require.NoError(t, err)
	require.Len(t, summaries, 2, convText(a))
	for _, s := range summaries {
		if s.ID == original.ID {
			continue
		}
		child, err := r.sessions.ReadSnapshot(s.ID)
		require.NoError(t, err)
		require.Error(t, session.ValidateWorkspace(child, "", dir))
		require.NoError(t, session.ValidateWorkspace(child, "", msg.dir))
		require.FileExists(t, filepath.Join(msg.dir, "code.txt"))
		require.NoFileExists(t, filepath.Join(msg.dir, "new.txt"))
		convContains(t, a, child.ID)
	}
}
