package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

// Drive the shared submission path, including a real tool round trip. The
// answer belongs to the active plan even when later prompts are parked.
func TestAnswerDuringPlanWithPausedQueue(t *testing.T) {
	r := newTestApp(t)
	a, err := New(r.app.deps)
	require.NoError(t, err)
	t.Cleanup(a.CancelPendingRequests)
	r.prov.turns = [][]provider.StreamEvent{
		{
			{Type: provider.EventTextDelta, TextDelta: "Checking the target."},
			{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{ID: "clarify", Name: "ask_user"}},
			{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{ArgumentsDelta: `{"question":"Which target?"}`}},
			{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{}},
			{Type: provider.EventDone},
		},
		planResponse("1. Update the chosen target."),
	}
	ready := make(chan struct{}, 1)
	a.approver.SetNotify(func() {
		select {
		case ready <- struct{}{}:
		default:
		}
	})
	send := func(text string) { a.updateInner(input.SubmitMsg{Text: text}) }
	send("/plan on")
	_, cmd := a.updateInner(input.SubmitMsg{Text: "Plan the migration"})
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		drainCancelledTurn(t, a, cmd)
		t.Fatal("no question reached the interactive inbox")
	}
	a.showPendingApproval()
	send("check the docs")
	send("/queue pause")
	send("/queue edit 1 check  both\nmanuals")
	send("/answer q1 literal  @target")
	newDrainPump(t, a, cmd).RunUntil(5*time.Second, func() bool { return !a.streaming })
	require.False(t, a.streaming)
	require.False(t, a.approval.Visible())
	require.Equal(t, permissions.ProfileSafe, a.currentPermissionPolicy().Profile())
	require.Equal(t, "1. Update the chosen target.", a.plan.text)
	require.False(t, a.plan.approved)
	require.True(t, a.queuePaused)
	require.Len(t, a.queuedInputs, 1)
	require.Equal(t, "check  both\nmanuals", a.queuedInputs[0].Text)
	require.NotContains(t, a.promptHistory, "/answer q1 literal  @target")
	require.NotContains(t, convText(a), "literal  @target")
	messages := r.sessions.Current().Messages
	require.Len(t, messages, 4)
	require.Contains(t, messages[2].Content, "literal  @target")
}

func TestInteractiveCommandsAvoidReplayAndCompletion(t *testing.T) {
	a := newTestApp(t).app
	a.recordHistory("earlier prompt")
	for _, text := range []string{
		"/answer q1 @sensitive",
		"/plan verify echo @sensitive",
		"/plan verify --run once",
		"/loop 5s /answer q1 @sensitive",
		"/loop 1m /plan verify echo @sensitive",
	} {
		a.input.SetValue(text)
		a.refreshAutocomplete()
		require.False(t, a.autocomplete.Visible(), text)
		a.updateInner(input.SubmitMsg{Text: text})
		require.Equal(t, []string{"earlier prompt"}, a.promptHistory)
		require.Empty(t, a.historyDraft)
		require.Empty(t, a.loops)
		require.False(t, a.streaming)
	}
	a.updateInner(input.SubmitMsg{Text: "/loop 5s /plan on"})
	require.False(t, a.planMode)
	require.Empty(t, a.loops)
	require.NotContains(t, convText(a), "@sensitive")
}

func TestShutdownCancelsConfirmedPlanCheck(t *testing.T) {
	r := approvedPlanRig(t)
	a := r.app
	runPlanInput(t, a, "/plan verify echo started > shutdown.txt")
	_, cmd := a.updateInner(input.SubmitMsg{Text: "/plan verify --run " + a.plan.pending.code})
	require.True(t, a.streaming)
	a.CancelPendingRequests()
	newDrainPump(t, a, cmd).RunUntil(5*time.Second, func() bool { return !a.streaming })
	require.Len(t, a.plan.checks, 1)
	require.Equal(t, "unverified", a.plan.checks[0].status)
	require.NoFileExists(t, filepath.Join(r.tmp, "shutdown.txt"))
}

func TestPlanCheckPreservesShellCheckpointCoverage(t *testing.T) {
	r := approvedPlanRig(t)
	root := newReviewProject(t, r)
	a := r.app
	a.deps.Tools.Register(tools.NewExecuteCommandTool(root))
	point := a.backups.Checkpoint()
	runPlanInput(t, a, "/plan verify echo checked > result.txt")
	require.NotNil(t, a.plan.pending)
	runPlanInput(t, a, "/plan verify --run "+a.plan.pending.code)
	require.FileExists(t, filepath.Join(root, "result.txt"))
	shell, incomplete := point.Coverage()
	require.True(t, shell)
	require.False(t, incomplete)
}

func TestScheduledCustomCommandCannotReplacePlanOrBecomeDraft(t *testing.T) {
	r, p := preflightRig(t)
	a := r.app
	a.slashRegistry().upsertCustom(SlashCommand{Name: "note", Source: "user", Body: "Review $ARGUMENTS"})
	a.handlePlanCommand([]string{"on"})
	a.plan = planState{session: r.sessions.Current().ID, revision: "original", text: "Plan to keep"}
	ls := &loopState{id: "loop1", mode: loopInterval, body: "/note recent changes"}
	cmd := a.runLoopBody(ls)
	newDrainPump(t, a, cmd).RunUntil(5*time.Second, func() bool { return !a.streaming })
	require.False(t, a.streaming)
	require.Empty(t, p.counted, "automatic prompts skip interactive preflight")
	require.Len(t, p.generated, 1)
	require.Equal(t, "original", a.plan.revision)
	require.Empty(t, a.queuedInputs)
}
