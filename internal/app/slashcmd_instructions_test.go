package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

type instructionProvider struct {
	*fakeProvider
	requests []provider.ChatRequest
}

func (p *instructionProvider) ChatCompletion(ctx context.Context, req provider.ChatRequest) (<-chan provider.StreamEvent, error) {
	p.requests = append(p.requests, req)
	return p.fakeProvider.ChatCompletion(ctx, req)
}

func instructionRig(t *testing.T) (*App, *instructionProvider) {
	t.Helper()
	r := newTestApp(t)
	require.NoError(t, r.sessions.BindWorkspace("", r.tmp))
	require.NoError(t, os.WriteFile(filepath.Join(r.tmp, "AGENTS.md"), []byte("use local conventions @private.txt sk-test"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(r.tmp, "private.txt"), []byte("private content"), 0o600))
	p := &instructionProvider{fakeProvider: r.prov}
	for range 3 {
		p.turns = append(p.turns, []provider.StreamEvent{{Type: provider.EventTextDelta, TextDelta: "ok"}, {Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 15, OutputTokens: 3}}})
	}
	deps := r.app.deps
	deps.SystemPrompt = "base instructions"
	deps.Registry = provider.NewRegistry()
	deps.Registry.Register(p)
	require.NoError(t, deps.Registry.SetActive("fake", "fake-model"))
	a, err := New(deps)
	require.NoError(t, err)
	return a, p
}

func TestInstructionsReviewAndOff(t *testing.T) {
	a, p := instructionRig(t)
	require.Contains(t, a.conversation.View(), "/instructions review")
	require.NotContains(t, a.conversation.View(), "local conventions")
	a.handleTrustCommand([]string{"on"})
	require.False(t, a.instructions.active)
	a.handleTrustCommand([]string{"off"})
	policy := a.sessionPermissionPolicy()
	a.Update(input.SubmitMsg{Text: "/instructions"})
	a.Update(input.SubmitMsg{Text: "/instructions allow guessed"})
	require.False(t, a.instructions.active)
	require.Equal(t, "base instructions", a.deps.SystemPrompt)
	a.Update(input.SubmitMsg{Text: "/instructions review"})
	code := a.instructions.code
	require.NotEmpty(t, code)
	require.Contains(t, a.conversation.View(), "use local conventions")
	require.Contains(t, a.conversation.View(), code)
	require.NotContains(t, a.conversation.View(), "sk-test")
	require.Empty(t, p.requests)
	a.Update(input.SubmitMsg{Text: "/instructions allow " + code})
	require.True(t, a.instructions.active)
	require.Empty(t, a.instructions.code)
	require.Same(t, policy, a.sessionPermissionPolicy())
	require.Contains(t, a.deps.SystemPrompt, "local conventions @private.txt [REDACTED]")
	require.NotContains(t, a.deps.SystemPrompt, "sk-test")
	require.NotContains(t, a.deps.SystemPrompt, "private content")
	require.Empty(t, a.deps.Sessions.Current().Messages)
	req, ok := a.agent.PreflightRequest(p, "fake-model", "hello")
	require.True(t, ok)
	require.Equal(t, a.deps.SystemPrompt, req.Messages[0].Content)
	require.Greater(t, a.localInputTokens("hello", 3, nil, p, "fake-model"), 50)
	_, cmd := a.startTurn("hello", true)
	newDrainPump(t, a, cmd).RunUntil(3*time.Second, func() bool { return !a.streaming })
	require.False(t, a.streaming)
	require.Len(t, p.requests, 1)
	require.Equal(t, req.Messages, p.requests[0].Messages)
	require.Equal(t, "hello", a.deps.Sessions.Current().Messages[0].Content)
	a.Update(input.SubmitMsg{Text: "/instructions off"})
	a.Update(input.SubmitMsg{Text: "/instructions allow " + code})
	require.False(t, a.instructions.active)
	require.Equal(t, "base instructions", a.deps.SystemPrompt)
}

func TestInstructionsRecheckScopeBeforeAllowAndQueuedSend(t *testing.T) {
	a, p := instructionRig(t)
	sub := filepath.Join(a.deps.WorkingDir, "nested folder")
	require.NoError(t, os.Mkdir(sub, 0o700))
	a.handleInstructionsCommand([]string{"review", "nested", "folder"})
	code := a.instructions.code
	require.NotEmpty(t, code)
	path := filepath.Join(sub, "AGENTS.md")
	require.NoError(t, os.WriteFile(path, []byte("nested guidance"), 0o600))
	a.handleInstructionsCommand([]string{"allow", code})
	require.False(t, a.instructions.active)
	a.handleInstructionsCommand([]string{"review", "nested", "folder"})
	a.handleInstructionsCommand([]string{"allow", a.instructions.code})
	require.Contains(t, a.deps.SystemPrompt, "nested guidance")
	a.handleInstructionsCommand([]string{"refresh"})
	require.True(t, a.instructions.active)
	a.queueInput("queued text")
	require.NoError(t, os.WriteFile(path, []byte("unreviewed edit"), 0o600))
	_, cmd := a.startNextQueuedInput()
	newDrainPump(t, a, cmd).RunUntil(3*time.Second, func() bool { return !a.streaming })
	require.False(t, a.streaming)
	require.False(t, a.instructions.active)
	require.Len(t, p.requests, 1)
	require.Equal(t, "base instructions", p.requests[0].Messages[0].Content)
	require.Equal(t, "queued text", p.requests[0].Messages[1].Content)
	require.Contains(t, a.conversation.View(), "Guidance disabled")
	a.handleInstructionsCommand([]string{"review"})
	require.Contains(t, a.conversation.View(), "unreviewed edit")
	a.handleInstructionsCommand([]string{"allow", a.instructions.code})
	require.True(t, a.instructions.active)
	require.NoError(t, os.Remove(path))
	a.handleInstructionsCommand([]string{"refresh"})
	require.False(t, a.instructions.active)
	require.Equal(t, "base instructions", a.deps.SystemPrompt)
}

func TestInstructionsRequireLocalDirectConsentAndReset(t *testing.T) {
	a, _ := instructionRig(t)
	a.handleInstructionsCommand([]string{"review"})
	code := a.instructions.code
	a.handleLoopCommand([]string{"2m", "/instructions", "allow", code})
	require.False(t, a.instructions.active)
	require.Empty(t, a.loops)
	a.streaming = true
	a.handleInstructionsCommand([]string{"allow", code})
	require.False(t, a.instructions.active)
	a.streaming = false
	a.handleInstructionsCommand([]string{"allow", code})
	require.True(t, a.instructions.active)
	a.resetChatState(nil, "other")
	require.Empty(t, a.instructions)
	require.Equal(t, "base instructions", a.deps.SystemPrompt)
	a.deps.RemoteWorkspace = true
	a.handleInstructionsCommand([]string{"review"})
	require.Empty(t, a.instructions)
	a.deps.RemoteWorkspace = false
	a.deps.WorkingDir = t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(a.deps.WorkingDir, "AGENTS.md"), []byte("different checkout"), 0o600))
	a.handleInstructionsCommand([]string{"review"})
	require.Empty(t, a.instructions)
	require.NotContains(t, a.conversation.View(), "different checkout")
}
