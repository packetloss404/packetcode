package agentview

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	jobspkg "github.com/packetcode/packetcode/internal/jobs"
)

func snap(id string, state string, created time.Time, prompt string) Job {
	j := Job{
		ID:        id,
		Provider:  "gemini",
		Model:     "gemini-2.5-flash",
		State:     state,
		CreatedAt: created,
		Prompt:    prompt,
	}
	j.Tokens.Input = 120
	j.Tokens.Output = 45
	if state != StateQueued && state != StateRunning {
		j.FinishedAt = created.Add(12 * time.Second)
	}
	return j
}

func key(s string) tea.KeyMsg {
	if len(s) == 1 {
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
	}
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func runCmd(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	require.NotNil(t, cmd)
	return cmd()
}

func TestAgentView_RendersGroupedJobRows(t *testing.T) {
	now := time.Now()
	m := New()
	m.Resize(120, 30)
	m.Show([]Job{
		snap("done1111", StateCompleted, now.Add(-4*time.Minute), "summarise auth"),
		snap("run11111", StateRunning, now.Add(-1*time.Minute), "find call sites"),
		snap("fail1111", StateFailed, now.Add(-2*time.Minute), "audit tests"),
		snap("cancel11", StateCancelled, now.Add(-3*time.Minute), "try old path"),
	})

	out := m.View()
	assert.Contains(t, out, "packetcode agents")
	assert.Contains(t, out, "Needs input")
	assert.Contains(t, out, "Working")
	assert.Contains(t, out, "Completed")
	assert.Contains(t, out, "Failed")
	assert.Contains(t, out, "Cancelled")
	assert.Contains(t, out, "run11111")
	assert.Contains(t, out, "done1111")
	assert.Contains(t, out, "gemini/gemini")
	assert.Contains(t, out, "$0.00")
	assert.Contains(t, out, "120/45")
	assert.Contains(t, out, "find call sites")
	assert.Contains(t, out, "p peek")
	assert.NotContains(t, out, "╭")
}

func TestAgentView_RendersStatusBadges(t *testing.T) {
	now := time.Now()
	waiting := snap("wait1111", StateRunning, now, "patch files")
	waiting.NeedsApproval = true
	waiting.LastMessage = "patch_file"
	done := snap("done1111", StateCompleted, now.Add(-time.Minute), "summarise")
	done.ResultStatus = "seen"
	done.CostUSD = 0.0123
	consumed := snap("used1111", StateCompleted, now.Add(-2*time.Minute), "waited")
	consumed.ResultStatus = "consumed"

	m := New()
	m.Resize(120, 30)
	m.Show([]Job{waiting, done, consumed})

	out := m.View()
	assert.Contains(t, out, "approval")
	assert.Contains(t, out, "seen")
	assert.Contains(t, out, "consumed")
	assert.Contains(t, out, "$0.01")
}

func TestAgentView_OnlySuccessfulJobsCountAsCompleted(t *testing.T) {
	now := time.Now()
	m := New()
	m.Resize(100, 30)
	m.Show([]Job{
		snap("done1111", StateCompleted, now, "done"),
		snap("fail1111", StateFailed, now, "failed"),
		snap("stop1111", StateCancelled, now, "cancelled"),
		snap("lost1111", StateAbandoned, now, "unknown"),
	})
	require.Contains(t, m.View(), "1 completed · 1 failed · 1 cancelled · 1 abandoned")
	m.Resize(72, 24)
	require.Contains(t, m.View(), "1 completed · 3 other")
}

func TestAgentView_RendersWorktreeDetailsFromSnapshot(t *testing.T) {
	now := time.Now()
	s := jobspkg.Snapshot{
		ID:             "wt111111",
		Provider:       "openai",
		Model:          "gpt-5",
		State:          jobspkg.StateCompleted,
		ResultStatus:   jobspkg.ResultStatusSeen,
		CreatedAt:      now.Add(-time.Minute),
		FinishedAt:     now,
		Summary:        "updated files",
		AllowWrite:     true,
		WorktreePath:   "wt/wt111111",
		WorktreeBranch: "packetcode-job-wt111111",
		WorktreeBase:   "deadbeef",
		Artifacts: []jobspkg.Artifact{{
			ID:      "A1",
			Kind:    "test",
			Summary: "go test ./... [exit 0]",
		}},
	}

	m := New()
	m.Resize(140, 20)
	m.Show([]jobspkg.Snapshot{s})

	out := m.View()
	assert.Contains(t, out, "worktree: wt/wt111111")
	assert.Contains(t, out, "packetcode-job-wt111111")
	assert.Contains(t, out, "deadbeef")
	assert.Contains(t, out, "artifacts:")
	assert.Contains(t, out, "test")
}

func TestAgentView_SelectionMovesAcrossGroups(t *testing.T) {
	now := time.Now()
	m := New()
	m.Resize(100, 20)
	m.Show([]Job{
		snap("done1111", StateCompleted, now.Add(-2*time.Minute), "done"),
		snap("run11111", StateRunning, now.Add(-1*time.Minute), "run"),
	})

	assert.Equal(t, "run11111", m.SelectedID())
	next, _ := m.Update(key("down"))
	assert.Equal(t, "done1111", next.SelectedID(), "down should skip the completed group header")

	next, _ = next.Update(key("up"))
	assert.Equal(t, "run11111", next.SelectedID(), "up should skip the active group header")
}

func TestAgentView_SelectionStaysVisibleAcrossMultilineRows(t *testing.T) {
	now := time.Now()
	var jobs []Job
	for _, id := range []string{"one", "two", "three", "four", "five", "six"} {
		jobs = append(jobs, snap(id, StateRunning, now, "review"))
	}
	m := New()
	m.Resize(72, 24)
	m.Show(jobs)
	for _, j := range jobs[1:] {
		m, _ = m.Update(key("down"))
		require.Contains(t, ansi.Strip(m.View()), "▶ ✻ "+j.ID+" ")
	}
	_, cancel := m.Update(key("c"))
	require.Equal(t, CancelMsg{JobID: "six"}, runCmd(t, cancel))

	// A live update can add detail lines above the current selection.
	jobs[4].TodosTotal = 3
	jobs[4].TodoCurrent = "checking changes"
	jobs[4].WorktreePath = "review-tree"
	m.SetJobs(jobs)
	require.Contains(t, ansi.Strip(m.View()), "▶ ✻ six ")
	m.Resize(72, 14)
	require.Contains(t, ansi.Strip(m.View()), "▶ ✻ six ")
	m, _ = m.Update(key("up"))
	require.Contains(t, ansi.Strip(m.View()), "▶ ✻ five ")
	m.Resize(72, 11)
	require.Contains(t, ansi.Strip(m.View()), "▶ ✻ five ")
	m.Resize(72, 18)
	require.Contains(t, m.View(), "three")
	m.Resize(72, 30)
	m, _ = m.Update(key("g"))
	require.Contains(t, ansi.Strip(m.View()), "▶ ✻ one ")
	require.Contains(t, m.View(), "Needs input")
}

func TestAgentView_CloseEmitsMessageAndHides(t *testing.T) {
	m := New()
	m.Resize(80, 20)
	m.Show([]Job{snap("run11111", StateRunning, time.Now(), "run")})

	next, cmd := m.Update(key("esc"))
	assert.False(t, next.Visible())
	_, ok := runCmd(t, cmd).(CloseMsg)
	assert.True(t, ok)
}

func TestAgentView_ActionMessagesUseSelectedJob(t *testing.T) {
	now := time.Now()
	done := snap("done1111", StateCompleted, now.Add(-2*time.Minute), "done")
	done.ResultStatus = "seen"
	m := New()
	m.Resize(100, 20)
	m.Show([]Job{
		done,
		snap("run11111", StateRunning, now.Add(-1*time.Minute), "run"),
	})
	_, cmd := m.Update(key("c"))
	assert.Equal(t, CancelMsg{JobID: "run11111"}, runCmd(t, cmd))
	_, cmd = m.Update(key("i"))
	assert.Nil(t, cmd, "running jobs cannot be injected")

	next, _ := m.Update(key("down"))
	require.Equal(t, "done1111", next.SelectedID())

	_, cmd = next.Update(key("p"))
	assert.Equal(t, PeekMsg{JobID: "done1111"}, runCmd(t, cmd))

	_, cmd = next.Update(key("enter"))
	assert.Equal(t, OpenMsg{JobID: "done1111"}, runCmd(t, cmd))

	_, cmd = next.Update(key("c"))
	assert.Nil(t, cmd, "terminal jobs cannot be cancelled from Agent View")

	_, cmd = next.Update(key("i"))
	assert.Equal(t, InjectMsg{JobID: "done1111"}, runCmd(t, cmd))

	_, cmd = next.Update(key("x"))
	assert.Equal(t, IgnoreMsg{JobID: "done1111"}, runCmd(t, cmd))
}

func TestFollowOnlyOfferedForRunningJobs(t *testing.T) {
	m := New()
	m.Resize(72, 24)
	for _, state := range []string{StateQueued, StateCompleted, StateCancelled, StateFailed, StateAbandoned} {
		m.Show([]Job{snap("other", state, time.Now(), "example")})
		require.NotContains(t, ansi.Strip(m.View()), "f follow")
		_, cmd := m.Update(key("f"))
		require.Nil(t, cmd)
	}
	job := snap("running", StateRunning, time.Now(), "example")
	m.Show([]Job{job})
	require.Contains(t, ansi.Strip(m.View()), "f follow")
	_, cmd := m.Update(key("f"))
	require.Equal(t, FollowMsg{JobID: "running"}, runCmd(t, cmd))
	_, cmd = m.Update(key("enter"))
	require.Equal(t, OpenMsg{JobID: "running"}, runCmd(t, cmd))

	job.LastActivity = "cancelling"
	m.SetJobs([]Job{job})
	out := ansi.Strip(m.View())
	require.Contains(t, out, "cancellation requested")
	require.Contains(t, out, "cancelling")
	require.NotContains(t, out, "c cancel")
	_, cmd = m.Update(key("c"))
	require.Nil(t, cmd)
}

func TestAgentView_EmptyShowsPlaceholderAndNoAction(t *testing.T) {
	m := New()
	m.Resize(80, 20)
	m.Show(nil)

	assert.Equal(t, "", m.SelectedID())
	assert.True(t, strings.Contains(m.View(), "Agents actively working in the background"))

	next, cmd := m.Update(key("enter"))
	assert.Equal(t, "", next.SelectedID())
	assert.Nil(t, cmd)
}

func TestAgentView_AbandonedJobRendersUnderItsOwnGroup(t *testing.T) {
	now := time.Now()
	lost := snap("lost1111", StateAbandoned, now.Add(-2*time.Minute), "reindex the repo")
	lost.AbandonCause = string(jobspkg.AbandonCauseTransportLost)
	lost.Error = "ssh: connection reset by peer"

	m := New()
	m.Resize(120, 30)
	m.Show([]Job{lost})

	out := m.View()
	// The job must be reachable at all: a group missing from rebuildRows'
	// order slice silently drops every job in it.
	assert.Equal(t, "lost1111", m.SelectedID())
	assert.Contains(t, out, "lost1111")
	assert.Contains(t, out, "Abandoned")
	assert.Contains(t, out, "outcome is unknown")
	assert.Contains(t, out, "not resumed")
	// Never presented as a clean stop or a finished run.
	assert.NotContains(t, out, "Cancelled")
	assert.NotContains(t, out, "Failed")
	assert.NotContains(t, out, "✓")
}

func TestAgentView_AbandonedStatusBadgeCarriesCause(t *testing.T) {
	now := time.Now()
	known := snap("lost1111", StateAbandoned, now.Add(-time.Minute), "reindex")
	known.AbandonCause = string(jobspkg.AbandonCauseAppExit)
	assert.Equal(t, "abandoned (app-exit)", statusBadge(known))

	// "unknown" adds nothing the state has not already said, so it is dropped.
	vague := snap("lost2222", StateAbandoned, now.Add(-time.Minute), "reindex")
	vague.AbandonCause = string(jobspkg.AbandonCauseUnknown)
	assert.Equal(t, "abandoned", statusBadge(vague))

	blank := snap("lost3333", StateAbandoned, now.Add(-time.Minute), "reindex")
	assert.Equal(t, "abandoned", statusBadge(blank))

	// A result-handling status must not overwrite the outcome, and neither may
	// a stale activity label left behind by the last thing the agent did.
	seen := snap("lost4444", StateAbandoned, now.Add(-time.Minute), "reindex")
	seen.ResultStatus = "seen"
	seen.LastActivity = "editing main.go"
	seen.AbandonCause = string(jobspkg.AbandonCauseTransportLost)
	assert.Equal(t, "abandoned (transport-lost)", statusBadge(seen))
}

func TestAgentView_AbandonedJobIsNotCancellableButIsDecidable(t *testing.T) {
	j := snap("lost1111", StateAbandoned, time.Now().Add(-time.Minute), "reindex")
	j.Error = "ssh: connection reset by peer"

	assert.Equal(t, groupAbandoned, groupForJob(j), "abandoned must not fall through to Working")
	assert.False(t, canCancel(j), "abandoned is terminal; there is nothing left to cancel")
	assert.True(t, canDecideResult(j), "the partial result must stay injectable or ignorable")

	m := New()
	m.Resize(120, 30)
	m.Show([]Job{j})
	require.Equal(t, "lost1111", m.SelectedID())

	_, cmd := m.Update(key("c"))
	assert.Nil(t, cmd, "abandoned jobs must not emit CancelMsg")

	_, cmd = m.Update(key("i"))
	assert.Equal(t, InjectMsg{JobID: "lost1111"}, runCmd(t, cmd))

	_, cmd = m.Update(key("x"))
	assert.Equal(t, IgnoreMsg{JobID: "lost1111"}, runCmd(t, cmd))

	assert.NotContains(t, m.View(), "c cancel")
	assert.Contains(t, m.View(), "i inject")
}

func TestAgentView_AbandonedGroupHiddenWhenEmpty(t *testing.T) {
	m := New()
	m.Resize(120, 30)
	m.Show([]Job{snap("run11111", StateRunning, time.Now(), "work")})

	assert.NotContains(t, m.View(), "Abandoned")
}

// An abandoned job whose result was already handled must show both facts.
// Showing only "injected" would hide that the work never finished; showing
// only "abandoned" would invite a second inject of a result already taken.
func TestStatusBadge_AbandonedKeepsFinalResultHandling(t *testing.T) {
	cases := []struct {
		status string
		want   string
	}{
		{"injected", "abandoned (transport-lost) · injected"},
		{"ignored", "abandoned (transport-lost) · ignored"},
		{"consumed", "abandoned (transport-lost) · consumed"},
		// Non-final handling states add nothing a user can act on.
		{"pending", "abandoned (transport-lost)"},
		{"seen", "abandoned (transport-lost)"},
		{"", "abandoned (transport-lost)"},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			got := statusBadge(Job{
				State:        StateAbandoned,
				AbandonCause: "transport-lost",
				ResultStatus: tc.status,
			})
			if got != tc.want {
				t.Fatalf("statusBadge = %q, want %q", got, tc.want)
			}
		})
	}
}

// Rows are sized with lipgloss.Width but were clipped by counting runes. Every
// styled segment carries ~15-20 runes of invisible SGR escape, so a row well
// inside the terminal width counted as far over it and was cut short —
// visibly, in the committed goldens, at ~35 of 100 columns with the age column
// lost entirely. This guards the fix without depending on golden regeneration.
func TestTruncate_MeasuresDisplayWidthNotRunes(t *testing.T) {
	// Literal escapes rather than theme styles: lipgloss suppresses colour
	// when there is no TTY, so styled output in a test would carry no escapes
	// at all and the regression could not be expressed. The goldens hit this
	// path because they are captured through a real PTY.
	styled := "\x1b[38;5;33ma1b2c3d4\x1b[0m  \x1b[38;5;250mrunning focused tests\x1b[0m"
	width := ansi.StringWidth(styled)
	if width >= len([]rune(styled)) {
		t.Fatalf("precondition: styled string should carry invisible escapes, width=%d runes=%d", width, len([]rune(styled)))
	}

	// Comfortably inside the budget: must come back untouched, escapes and all.
	if got := truncate(styled, width+20); got != styled {
		t.Fatalf("a row inside the width budget was altered:\n got %q\nwant %q", got, styled)
	}

	// Over budget: clipped to display columns, never to rune count.
	got := truncate(styled, 12)
	if w := ansi.StringWidth(got); w > 12 {
		t.Fatalf("truncate exceeded its column budget: width=%d, %q", w, got)
	}
	if !strings.Contains(got, "…") {
		t.Fatalf("an over-budget row should show an ellipsis, got %q", got)
	}
}

func TestTruncate_NonPositiveWidthIsEmpty(t *testing.T) {
	for _, w := range []int{0, -1, -50} {
		if got := truncate("anything", w); got != "" {
			t.Fatalf("truncate(_, %d) = %q, want empty", w, got)
		}
	}
}

// The row has one line to spare, so it answers "what is it doing now" rather
// than listing the plan. In-progress wins; a plan not yet started falls back to
// its first pending item.
func TestTodoLine_ReportsProgressAndTheLiveItem(t *testing.T) {
	cases := []struct {
		name  string
		job   Job
		want  string
		empty bool
	}{
		{
			name:  "no plan renders nothing",
			job:   Job{},
			empty: true,
		},
		{
			name: "in-progress item is the live one",
			job:  Job{TodosTotal: 3, TodosDone: 1, TodoCurrent: "make the change"},
			want: "todos 1/3 · make the change",
		},
		{
			name: "a finished plan still reports its counts",
			job:  Job{TodosTotal: 3, TodosDone: 3},
			want: "todos 3/3",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.TrimSpace(todoLine(tc.job))
			if tc.empty {
				if got != "" {
					t.Fatalf("want no line, got %q", got)
				}
				return
			}
			if got != tc.want {
				t.Fatalf("todoLine = %q, want %q", got, tc.want)
			}
		})
	}
}

// currentTodo prefers in_progress, then the first pending. todo_write permits
// only one in_progress, so preferring it is unambiguous.
func TestCurrentTodo_PrefersInProgressThenPending(t *testing.T) {
	items := []jobspkg.TodoItem{
		{Content: "done", Status: jobspkg.TodoCompleted},
		{Content: "next up", Status: jobspkg.TodoPending},
		{Content: "on it", Status: jobspkg.TodoInProgress},
	}
	if got := currentTodo(items); got != "on it" {
		t.Fatalf("currentTodo = %q, want the in-progress item", got)
	}
	if got := currentTodo(items[:2]); got != "next up" {
		t.Fatalf("with nothing in progress, currentTodo = %q, want the first pending", got)
	}
	if got := currentTodo([]jobspkg.TodoItem{{Content: "done", Status: jobspkg.TodoCompleted}}); got != "" {
		t.Fatalf("a fully completed plan has no live item, got %q", got)
	}
	if got := countTodosDone(items); got != 1 {
		t.Fatalf("countTodosDone = %d, want 1", got)
	}
}

// A background agent's plan has to reach the rendered view, not just the model.
func TestRender_ShowsABackgroundAgentsPlan(t *testing.T) {
	m := New()
	m.Resize(100, 30)
	m.Show([]jobspkg.Snapshot{{
		ID:    "bg123456",
		State: jobspkg.StateRunning,
		Todos: []jobspkg.TodoItem{
			{Content: "read the code", Status: jobspkg.TodoCompleted},
			{Content: "make the change", Status: jobspkg.TodoInProgress},
		},
	}})
	out := m.View()
	if !strings.Contains(out, "todos 1/2") {
		t.Fatalf("Agent View should show plan progress:\n%s", out)
	}
	if !strings.Contains(out, "make the change") {
		t.Fatalf("Agent View should name the live item:\n%s", out)
	}
}

// TestAgentView_DistinguishesQuestionFromApproval: a job blocked on a tool
// approval sets both jobs.Snapshot bits, so the view has to derive the two
// states rather than read them. Without that, an agent with a question for the
// user is indistinguishable from one waiting on a y/n permission decision.
func TestAgentView_DistinguishesQuestionFromApproval(t *testing.T) {
	now := time.Now()
	approving := jobspkg.Snapshot{
		ID: "appr1111", Provider: "gemini", Model: "gemini-2.5-flash",
		State: jobspkg.StateRunning, CreatedAt: now, Prompt: "patch files",
		LastMessage: "patch_file", NeedsInput: true, NeedsApproval: true,
	}
	asking := jobspkg.Snapshot{
		ID: "ask22222", Provider: "gemini", Model: "gemini-2.5-flash",
		State: jobspkg.StateRunning, CreatedAt: now, Prompt: "which branch?",
		LastMessage: "which branch should I target?", NeedsInput: true,
	}

	gotApproving := fromSnapshot(approving)
	require.True(t, gotApproving.NeedsApproval)
	require.False(t, gotApproving.NeedsInput, "an approval must not also read as a question")
	require.True(t, gotApproving.Blocked())

	gotAsking := fromSnapshot(asking)
	require.True(t, gotAsking.NeedsInput)
	require.False(t, gotAsking.NeedsApproval)
	require.True(t, gotAsking.Blocked())

	m := New()
	m.Resize(120, 30)
	m.Show([]Job{gotApproving, gotAsking})
	out := ansi.Strip(m.View())
	assert.Contains(t, out, "needs approval: patch_file")
	assert.Contains(t, out, "needs input: which branch should I target?")
	// Both still wait in the same section: either way a human is the blocker.
	assert.Contains(t, out, "Needs input")
}

func TestUnsavedRecordBadgeClearsAfterRetry(t *testing.T) {
	m := New()
	m.Resize(45, 20)
	s := jobspkg.Snapshot{ID: "abcdef01", State: jobspkg.StateCompleted, Unsaved: true}
	m.Show([]jobspkg.Snapshot{s})
	assert.Contains(t, ansi.Strip(m.View()), "UNSAVED /jobs retry")
	s.Unsaved = false
	m.SetJobs([]jobspkg.Snapshot{s})
	assert.NotContains(t, ansi.Strip(m.View()), "UNSAVED")
}
func TestAgentViewMCPHealthPreservesViewport(t *testing.T) {
	m := New()
	m.Resize(80, 24)
	m.Show([]Job{})
	before := m.View()
	m.SetMCPHealth("MCP docs exited · /mcp status docs")
	after := m.View()
	require.Contains(t, after, "/mcp status docs")
	require.Equal(t, strings.Count(before, "\n"), strings.Count(after, "\n"))
}
