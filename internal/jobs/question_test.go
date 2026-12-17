package jobs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/computers"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/tools"
)

type jobQuestioner struct {
	fakeApprover
	request chan string
	answer  chan tools.Answer
}

func (q *jobQuestioner) AskUser(ctx context.Context, jobID string, prompt tools.Question) (tools.Answer, error) {
	q.request <- jobID
	select {
	case <-ctx.Done():
		return tools.Answer{}, ctx.Err()
	case answer := <-q.answer:
		return answer, nil
	}
}

func questionProvider() *scriptedProvider {
	return &scriptedProvider{turns: [][]provider.StreamEvent{{
		{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: 0, ID: "ask1", Name: "ask_user"}},
		{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{Index: 0, ArgumentsDelta: `{"question":"Choose a test","choices":["Smoke","All"]}`}},
		{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: 0}},
		{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 22, OutputTokens: 7}},
	}, scriptedHello()[0]}}
}

func TestAskUserJobIdentityAndActivity(t *testing.T) {
	for _, mode := range []string{"read-only", "write", "remote", "cancel", "headless"} {
		t.Run(mode, func(t *testing.T) {
			p := questionProvider()
			q := &jobQuestioner{request: make(chan string, 1), answer: make(chan tools.Answer, 1)}
			m, _ := newTestManager(t, p, func(c *Config) {
				if mode == "write" {
					c.Root = initTestGitRepo(t)
					c.WorktreesDir = t.TempDir()
				}
				if mode == "remote" {
					c.DefaultWorkspace = testRemoteWorkspace("ssh", "pc-job", "/srv/project")
					c.OpenBackend = func(_ context.Context, w Workspace) (computers.RuntimeBackend, error) {
						return &fakeRemoteBackend{id: w.ComputerID, root: w.WorkingDir}, nil
					}
				}
				c.PermissionPolicy = permissions.DefaultPolicy().WithProfile(permissions.ProfileSafe)
				// Foreground tool must not be shared with a worker.
				c.Tools.Register(tools.NewAskUserTool(q, "", nil))
			})
			if mode != "headless" {
				m.SetApprover(q)
			}
			s, issue := m.Spawn(SpawnRequest{Prompt: "review", AllowWrite: mode == "write"})
			require.Nil(t, issue)
			if mode == "headless" {
				got := waitTerminal(t, m, s.ID, StateFailed)
				require.Contains(t, got.Error, "interactive answers unavailable")
				req := p.snapshotRequests()
				require.Len(t, req, 1)
				for _, def := range req[0].Tools {
					require.NotEqual(t, "ask_user", def.Name)
				}
				return
			}
			select {
			case id := <-q.request:
				require.Equal(t, s.ID, id)
			case <-time.After(testwait.Timeout(time.Second)):
				snap, _ := m.Get(s.ID)
				t.Fatalf("job did not ask: %+v", snap)
			}
			waitFor(t, time.Second, "awaiting user", func() bool {
				snap, _ := m.Get(s.ID)
				return snap.AwaitingAnswer() && !snap.NeedsApproval && snap.LastMessage == "Choose a test"
			})
			require.Empty(t, q.snapshotCalls())
			if mode == "cancel" {
				require.True(t, m.Cancel(s.ID))
				got := waitTerminal(t, m, s.ID, StateCancelled)
				require.False(t, got.Blocked())
				require.Len(t, p.snapshotRequests(), 1)
				return
			}
			q.answer <- tools.Answer{Text: "only the example fixture"}
			got := waitTerminal(t, m, s.ID, StateCompleted)
			require.False(t, got.Blocked())
			require.NotContains(t, got.LastMessage, "only the example fixture")
			require.Empty(t, got.Artifacts)
			req := p.snapshotRequests()
			require.Len(t, req, 2)
			require.JSONEq(t, `{"answer":"only the example fixture"}`, lastToolContent(req[1]))
		})
	}
}
