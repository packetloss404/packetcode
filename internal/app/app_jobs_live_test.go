package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/testwait"
)

type liveJobProvider struct {
	*fakeProvider
	streams map[string]chan provider.StreamEvent
}

func (p liveJobProvider) ChatCompletion(ctx context.Context, req provider.ChatRequest) (<-chan provider.StreamEvent, error) {
	in := p.streams[req.Messages[len(req.Messages)-1].Content]
	out := make(chan provider.StreamEvent, 8)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case ev := <-in:
				out <- ev
				if ev.Type == provider.EventDone {
					return
				}
			}
		}
	}()
	return out, nil
}

func TestAgentFollowIsExplicitAndStaysOutOfChat(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	a.resize(100, 30)
	first := make(chan provider.StreamEvent, 8)
	second := make(chan provider.StreamEvent, 8)
	reg := provider.NewRegistry()
	reg.Register(liveJobProvider{r.prov, map[string]chan provider.StreamEvent{
		"private prompt one": first, "private prompt two": second,
	}})
	require.NoError(t, reg.SetActive("fake", "fake-model"))
	m, _, err := jobs.NewManager(jobs.Config{
		Registry: reg, Tools: a.deps.Tools, MainSessions: r.sessions,
		SessionsDir: filepath.Join(r.tmp, "sessions"), BackupsDir: filepath.Join(r.tmp, "backups"),
		JobsDir: filepath.Join(r.tmp, "jobs"), CostTracker: r.tracker,
		Root: r.tmp, OutputFilter: redact.New("synthetic/job-secret"),
	})
	require.NoError(t, err)
	timeout := testwait.Timeout(5 * time.Second)
	t.Cleanup(func() { require.NoError(t, m.Shutdown(timeout)) })
	a.jobs, a.deps.Jobs = m, m
	press := func(key string) tea.Cmd {
		_, cmd := a.updateInner(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
		return cmd
	}
	update := func(id string, contains string) jobs.Snapshot {
		var s jobs.Snapshot
		require.Eventually(t, func() bool {
			s, _ = m.Get(id)
			return strings.Contains(s.LastMessage, contains)
		}, timeout, time.Millisecond)
		_, _ = a.updateInner(jobUpdateMsg{Snap: s})
		return s
	}

	one, issue := m.Spawn(jobs.SpawnRequest{Prompt: "private prompt one"})
	require.Nil(t, issue)
	first <- provider.StreamEvent{Type: provider.EventReasoningDelta, TextDelta: "private reasoning"}
	first <- provider.StreamEvent{Type: provider.EventTextDelta, TextDelta: "first output synthetic/"}
	old := update(one.ID, "first output")
	a.showAgentView()
	require.False(t, a.jobsPanel.Visible())
	resolveCmd(t, a, routeKey(t, a, "enter"))
	require.False(t, a.jobsPanel.Live())
	require.NotContains(t, a.jobsPanel.View(), "first output")
	routeKey(t, a, "esc")
	resolveCmd(t, a, press("f"))
	require.True(t, a.jobsPanel.Live())
	require.Contains(t, a.jobsPanel.View(), "first output")
	require.NotContains(t, a.jobsPanel.View(), "synthetic")
	require.NotContains(t, a.jobsPanel.View(), "private")
	first <- provider.StreamEvent{Type: provider.EventTextDelta, TextDelta: "job-secret visible"}
	update(one.ID, "visible")
	require.Contains(t, a.jobsPanel.View(), "first output [REDACTED] visible")
	require.Empty(t, r.sessions.Current().Messages)
	require.NotContains(t, convText(a), "first output")

	routeKey(t, a, "esc")
	require.False(t, a.jobsPanel.Live())
	require.True(t, a.agentView.Visible())
	stale := press("f")
	two, issue := m.Spawn(jobs.SpawnRequest{Prompt: "private prompt two"})
	require.Nil(t, issue)
	second <- provider.StreamEvent{Type: provider.EventTextDelta, TextDelta: "second output synthetic/"}
	update(two.ID, "second output")
	_, _ = a.updateInner(tea.KeyMsg{Type: tea.KeyUp})
	require.Equal(t, two.ID, a.agentView.SelectedID())
	resolveCmd(t, a, stale)
	require.False(t, a.jobsPanel.Visible())
	resolveCmd(t, a, press("f"))
	require.Equal(t, two.ID, a.jobsPanel.JobID())
	_, _ = a.updateInner(jobUpdateMsg{Snap: old})
	require.Contains(t, a.jobsPanel.View(), "second output")
	require.NotContains(t, a.jobsPanel.View(), "first output")
	require.NotContains(t, a.jobsPanel.View(), "synthetic")
	press("q")
	_, _ = a.updateInner(tea.KeyMsg{Type: tea.KeyDown})
	resolveCmd(t, a, press("f"))
	require.Equal(t, one.ID, a.jobsPanel.JobID())

	first <- provider.StreamEvent{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 2}}
	var terminal jobs.Snapshot
	require.Eventually(t, func() bool {
		terminal, _ = m.Get(one.ID)
		return terminal.State.IsTerminal()
	}, timeout, time.Millisecond)
	_, _ = a.updateInner(jobUpdateMsg{Snap: terminal})
	_, _ = a.updateInner(jobUpdateMsg{Snap: old})
	require.True(t, a.jobsPanel.Live())
	view := a.jobsPanel.View()
	require.Contains(t, view, "completed")
	require.Contains(t, view, "first output [REDACTED] visible")
	require.NotContains(t, view, "private")
	require.NotContains(t, view, "synthetic")
	require.Empty(t, r.sessions.Current().Messages)
	seen, _ := m.Get(one.ID)
	require.Equal(t, jobs.ResultStatusSeen, seen.ResultStatus)

	routeKey(t, a, "esc")
	_, _ = a.handleCancelCommand([]string{"all"})
	require.Contains(t, convText(a), "[cancellation requested for 1 job]")
	require.NotContains(t, convText(a), "cancelled 1 job")
	require.Eventually(t, func() bool {
		s, _ := m.Get(two.ID)
		return s.State == jobs.StateCancelled
	}, timeout, time.Millisecond)
	_, msgs, ok := m.LiveTranscript(two.ID)
	require.True(t, ok)
	require.Equal(t, []provider.Message{{Role: provider.RoleAssistant, Content: "second output "}}, msgs)
	require.Empty(t, r.sessions.Current().Messages)
}
