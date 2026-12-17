package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

func TestQueueResumePreservesDraftWithChangedDestination(t *testing.T) {
	for _, test := range []struct {
		name, notice string
		stage        func(*testAppRig, *queuedInput)
	}{
		{
			name:   "image model changed",
			notice: "Image destination changed or unavailable.",
			stage: func(r *testAppRig, draft *queuedInput) {
				draft.images = &agent.ImageTurn{Provider: r.prov, Model: "fake-mini", Session: r.sessions.Current().ID}
			},
		},
		{
			name:   "approved plan changed",
			notice: "Plan or permission mode changed.",
			stage: func(r *testAppRig, draft *queuedInput) {
				draft.plan = &planPrompt{session: r.sessions.Current().ID, revision: "previous", policy: r.app.currentPermissionPolicy()}
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newTestApp(t)
			a := r.app
			draft := queuedInput{Text: "first draft", Display: "first prompt"}
			test.stage(r, &draft)
			following := queuedInput{Text: "following draft"}
			a.queuedInputs = []queuedInput{draft, following}
			a.queuePaused = true

			_, cmd := a.handleQueueCommand([]string{"resume"})

			require.Nil(t, cmd)
			require.False(t, a.streaming)
			require.True(t, a.queuePaused)
			require.Equal(t, 1, strings.Count(flattenSpace(convText(a)), test.notice))
			require.Equal(t, []queuedInput{draft, following}, a.queuedInputs)
		})
	}
}

func TestQueueEditsPreserveWhitespaceAndSendInChosenOrder(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	a.streaming = true
	a.Update(input.SubmitMsg{Text: "first"})
	a.Update(input.SubmitMsg{Text: "original"})
	a.Update(input.SubmitMsg{Text: "last"})
	original := a.queuedInputs[1]
	a.Update(input.SubmitMsg{Text: "/queue edit 2"})
	require.Equal(t, "/queue edit 2 original", a.input.Value())
	require.Equal(t, original, a.queuedInputs[1])
	require.True(t, a.queuePaused)
	a.Update(agentDoneMsg{})
	require.False(t, a.streaming)
	require.Len(t, a.queuedInputs, 3)
	want := "  indented line\n\n    keep  42\n"
	a.Update(input.SubmitMsg{Text: "  /queue  edit\t2 " + want})
	require.Equal(t, want, a.queuedInputs[1].Text)
	require.Equal(t, want, a.queuedInputs[1].Label())
	require.Equal(t, original.At, a.queuedInputs[1].At)
	a.Update(input.SubmitMsg{Text: "/queue move 2 1"})
	a.Update(input.SubmitMsg{Text: "/queue move 2 3"})
	require.Equal(t, want, a.queuedInputs[0].Text)
	require.Equal(t, "last", a.queuedInputs[1].Text)
	require.Equal(t, "first", a.queuedInputs[2].Text)
	require.True(t, a.queuePaused)
	for range 3 {
		r.prov.turns = append(r.prov.turns, []provider.StreamEvent{{Type: provider.EventTextDelta, TextDelta: "OK"}, {Type: provider.EventDone}})
	}
	wireAgent(r, r.prov)
	_, cmd := a.Update(input.SubmitMsg{Text: "/queue resume"})
	newDrainPump(t, a, cmd).RunUntil(3*time.Second, func() bool { return !a.streaming })
	require.False(t, a.streaming)
	require.Empty(t, a.queuedInputs)
	require.False(t, a.queuePaused)
	var sent []string
	for _, m := range r.sessions.Current().Messages {
		if m.Role == provider.RoleUser {
			sent = append(sent, m.Content)
		}
	}
	require.Equal(t, []string{want, "last", "first"}, sent)
}

func TestQueueTakeReclaimsLiteralCommandsWithoutDispatch(t *testing.T) {
	a := newTestApp(t).app
	a.streaming = true
	for _, want := range []string{"/exit", "  /trust on\n", "//queue clear", "fix unit tests\nthen report"} {
		a.queueInput(want)
		a.Update(input.SubmitMsg{Text: "/queue take 1"})
		require.Empty(t, a.queuedInputs)
		inputText := a.input.Value()
		if strings.HasPrefix(strings.TrimSpace(want), "/") {
			require.True(t, strings.HasPrefix(strings.TrimSpace(inputText), "//"))
		}
		_, cmd := a.updateInner(input.SubmitMsg{Text: inputText})
		require.Nil(t, cmd)
		require.Len(t, a.queuedInputs, 1)
		require.Equal(t, want, a.queuedInputs[0].Text)
		a.clearQueuedInputs()
	}
}

func TestQueueSkillRebuildsFromInvocationOnly(t *testing.T) {
	r, _ := skillRig(t, "Skill body with @secret.md")
	a := r.app
	require.NoError(t, os.WriteFile(filepath.Join(r.tmp, "secret.md"), []byte("hidden body"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(r.tmp, "target.md"), []byte("selected file"), 0600))
	a.streaming = true
	a.queueInput("ordinary")
	a.Update(input.SubmitMsg{Text: "/deploy before"})
	q := a.queuedInputs[1]
	require.True(t, q.Authored)
	require.NotNil(t, q.SkillGrant)
	a.Update(input.SubmitMsg{Text: "/queue move 2 1"})
	require.Equal(t, q, a.queuedInputs[0])
	a.Update(input.SubmitMsg{Text: "/queue edit 1 /trust on"})
	require.Equal(t, q, a.queuedInputs[0])
	a.Update(input.SubmitMsg{Text: "/queue edit 1"})
	require.Equal(t, "/queue edit 1 /deploy before", a.input.Value())
	a.Update(input.SubmitMsg{Text: "/queue edit 1 /deploy @target.md"})
	edited := a.queuedInputs[0]
	require.Equal(t, "/deploy @target.md", edited.Display)
	require.True(t, edited.Authored)
	require.Equal(t, q.SkillGrant, edited.SkillGrant)
	require.Nil(t, a.activeSkillGrant)
	require.Contains(t, edited.Text, "selected file")
	require.Contains(t, edited.Text, "Skill body with @secret.md")
	require.NotContains(t, edited.Text, "hidden body")
	require.NotContains(t, edited.Text, "before")
	require.Len(t, edited.Attached, 1)
	require.NotContains(t, a.renderQueue(), "Skill body")
	a.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
	require.Equal(t, edited, a.queuedInputs[0])
	a.Update(input.SubmitMsg{Text: "/queue take 1"})
	require.Equal(t, "/deploy @target.md", a.input.Value())
	require.Nil(t, a.activeSkillGrant)
	require.Len(t, a.queuedInputs, 1)
	require.True(t, a.queuePaused)
}

func TestQueueMarkdownReclaimsTypedInvocation(t *testing.T) {
	a := newTestApp(t).app
	a.streaming = true
	a.slashRegistry().upsertCustom(SlashCommand{Name: "note", Source: "user", Body: "Draft a memo about $ARGUMENTS"})
	a.Update(input.SubmitMsg{Text: "/note first"})
	require.Equal(t, "Draft a memo about first", a.queuedInputs[0].Text)
	a.Update(input.SubmitMsg{Text: "/queue edit 1 /note last"})
	require.Equal(t, "Draft a memo about last", a.queuedInputs[0].Text)
	a.Update(input.SubmitMsg{Text: "/queue take 1"})
	require.Equal(t, "/note last", a.input.Value())
}

func TestQueueCannotResumeRevokedSkill(t *testing.T) {
	r := lifecycleSkillRig(t)
	a := r.app
	a.streaming = true
	a.Update(input.SubmitMsg{Text: "/deploy first"})
	a.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
	a.Update(agentDoneMsg{})
	a.slashCommands = NewBuiltinSlashRegistry()
	a.Update(input.SubmitMsg{Text: "/queue resume"})
	require.False(t, a.streaming)
	require.True(t, a.queuePaused)
	require.Len(t, a.queuedInputs, 1)
	require.Nil(t, a.activeSkillGrant)
	require.Zero(t, atomic.LoadInt32(&r.prov.turnIdx))
	convContains(t, a, "queued skill changed or was disabled")
}

func TestQueueComposerSurvivesAutomaticLoopCallbacks(t *testing.T) {
	a := newTestApp(t).app
	a.queueInput("recover my draft")
	a.Update(input.SubmitMsg{Text: "/queue edit 1"})
	draft := a.input.Value()
	ls := &loopState{id: "loop1", mode: loopSelfPaced, body: "repeat"}
	a.loops = map[string]*loopState{ls.id: ls}
	a.runLoopBody(ls)
	require.Equal(t, draft, a.input.Value())
	require.Len(t, a.queuedInputs, 2)
	a.Update(input.SubmitMsg{Text: "/queue drop 2"})
	a.Update(input.SubmitMsg{Text: "/queue take 1"})
	require.Equal(t, "recover my draft", a.input.Value())
	ls = &loopState{id: "loop2", mode: loopInterval, interval: time.Hour, body: "/cost"}
	a.loops[ls.id] = ls
	a.updateInner(loopTickMsg{id: ls.id})
	require.Zero(t, ls.iterations)
	require.Equal(t, "recover my draft", a.input.Value())
}

func TestQueueGeneratedIterationsCannotBeEditedMovedOrTaken(t *testing.T) {
	for name, q := range map[string]queuedInput{
		"plan":     {plan: &planPrompt{}},
		"goal":     {goal: &goalState{}},
		"loop":     {LoopID: "loop1"},
		"interval": {SourceLoopID: "loop1"},
	} {
		t.Run(name, func(t *testing.T) {
			a := newTestApp(t).app
			a.streaming = true
			q.Text = "hidden metadata"
			q.Display = "activity"
			a.queuedInputs = []queuedInput{{Text: "first"}, q, {Text: "last"}}
			for _, action := range []string{"edit 2", "edit 2 literal", "take 2", "move 2 1", "move 3 1", "move 1 3", "move 1 2"} {
				a.Update(input.SubmitMsg{Text: "/queue " + action})
				require.Equal(t, []queuedInput{{Text: "first"}, q, {Text: "last"}}, a.queuedInputs)
				require.Empty(t, a.input.Value())
			}
			require.NotContains(t, a.renderQueue(), q.Text)
			require.NotContains(t, convText(a), q.Text)
			a.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
			require.True(t, a.queuePaused)
			require.Equal(t, []queuedInput{{Text: "first"}, {Text: "last"}}, a.queuedInputs)
		})
	}
}

func TestQueueCancelledAutomaticCompactionPreservesOnlyManualDrafts(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	a.streaming = true
	a.cancelTurn = func() {}
	a.enqueueTurn(turnOptions{display: "try again", text: "try again", emitUser: true}, true)
	a.handleLoopCommand([]string{"1m", "build"})
	a.queueInput("next")
	a.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
	require.Empty(t, a.loops)
	require.Len(t, a.queuedInputs, 2)
	require.True(t, a.queuePaused)
	require.Equal(t, r.sessions.Current().ID, a.queuedInputs[0].CompactSessionID)
	a.Update(input.SubmitMsg{Text: "/queue edit 1 changed"})
	require.Empty(t, a.queuedInputs[0].CompactSessionID)
	require.Equal(t, "changed", a.queuedInputs[0].Text)
	require.True(t, a.queuePaused)
}

func TestQueueManualPauseBlocksLoopResumeAndCatalogCancel(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	_, cmd := a.handleModelCommand([]string{"fake-mini"})
	require.NotNil(t, cmd)
	a.queueInput("manual")
	a.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
	require.True(t, a.queuePaused)
	require.Len(t, a.queuedInputs, 1)
	a.handleLoopCommand([]string{"1m", "/queue", "resume"})
	require.Empty(t, a.loops)
	require.True(t, a.queuePaused)
	require.Len(t, a.queuedInputs, 1)
	require.Zero(t, atomic.LoadInt32(&r.prov.turnIdx))
}

func TestQueueInvalidArgumentsAndPagination(t *testing.T) {
	a := newTestApp(t).app
	for i := 1; i <= 23; i++ {
		a.queueInput(fmt.Sprintf("item-%d", i))
	}
	a.Update(input.SubmitMsg{Text: "/queue pause"})
	require.True(t, a.queuePaused)
	require.Contains(t, a.renderQueue(), "page 1 of 2")
	require.NotContains(t, a.renderQueue(), "item-21")
	a.Update(input.SubmitMsg{Text: "/queue list 2"})
	convContains(t, a, "page 2 of 2")
	require.Contains(t, a.renderQueuePage(2), "\n21  ")
	require.Contains(t, a.renderQueuePage(2), "item-21")
	before := append([]queuedInput(nil), a.queuedInputs...)
	for _, bad := range []string{"resume now", "pause now", "list 0", "list 9999", "list q", "list 2 2", "move", "move -4 2", "move 1 0", "move 1 24", "move 24 1", "move 1 q", "move 1 2 3", "take 1 2", "edit 0 text", "take 24", "edit q b", "edit", "clear 1"} {
		a.Update(input.SubmitMsg{Text: "/queue " + bad})
		require.True(t, a.queuePaused, bad)
		require.Equal(t, before, a.queuedInputs, bad)
	}
}
