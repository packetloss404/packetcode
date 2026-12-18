package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/cost"
	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/subq"
	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

const summaryReceipt = `{"prompt_tokens":40,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":10},"completion_tokens_details":{"reasoning_tokens":12}}`

func savantRig(t *testing.T, handler http.HandlerFunc) *testAppRig {
	t.Helper()
	r := newTestApp(t)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	p := subq.NewWithBaseURL(srv.URL, "synthetic-app")
	r.reg.Register(p)
	r.reg.SetCachedModels(subq.Slug, []provider.Model{{ID: subq.DefaultModel}})
	require.NoError(t, r.reg.SetActive(subq.Slug, subq.DefaultModel))
	_, err := r.sessions.New(subq.Slug, subq.DefaultModel)
	require.NoError(t, err)
	r.tracker, err = cost.NewTracker(filepath.Join(r.tmp, "receipts.json"), func(slug, id string) (float64, float64) {
		if slug == "fake" {
			return 1, 2
		}
		return p.Pricing(id)
	})
	require.NoError(t, err)
	r.tracker.SetCacheRates(func(_, id string) (float64, float64) { return p.CacheMultipliers(id) })
	r.app.deps.CostTracker = r.tracker
	r.app.deps.Tools.Register(tools.NewListDirectoryTool(r.tmp))
	r.app.agent = agent.New(agent.Config{Registry: r.reg, Session: r.sessions, Tools: r.app.deps.Tools, CostTracker: r.tracker, Approver: agent.AutoApprove()})
	r.app.resize(96, 30)
	return r
}

func TestSubQUncertainDeliveryPausesUnsentDrafts(t *testing.T) {
	var requests atomic.Int32
	r := savantRig(t, func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	})
	a := r.app
	_, cmd := a.Update(input.SubmitMsg{Text: "review the code"})
	a.Update(input.SubmitMsg{Text: "first follow-up"})
	a.Update(input.SubmitMsg{Text: "second follow-up"})
	newDrainPump(t, a, cmd).RunUntil(5*time.Second, func() bool { return !a.streaming })
	convContains(t, a, "SubQ delivery uncertain")
	require.True(t, a.queuePaused)
	require.Len(t, a.queuedInputs, 2)
	require.Equal(t, "first follow-up", a.queuedInputs[0].Text)
	require.EqualValues(t, 1, requests.Load())
	require.EqualValues(t, 1, r.sessions.Current().TokenUsage.UnconfirmedRequests)

	_, cmd = a.Update(input.SubmitMsg{Text: "/queue resume"})
	newDrainPump(t, a, cmd).RunUntil(5*time.Second, func() bool { return !a.streaming })
	convContains(t, a, "resuming queued prompts from the next unsent draft")
	require.True(t, a.queuePaused)
	require.Len(t, a.queuedInputs, 1)
	require.Equal(t, "second follow-up", a.queuedInputs[0].Text)
	require.EqualValues(t, 2, requests.Load())
	require.EqualValues(t, 2, r.sessions.Current().TokenUsage.UnconfirmedRequests)
}

func TestSubQCompactionLengthLedger(t *testing.T) {
	r := savantRig(t, func(w http.ResponseWriter, req *http.Request) {
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"},\"finish_reason\":\"length\"}],\"usage\":%s}\n\ndata: [DONE]\n\n", summaryReceipt)
	})
	for _, s := range []string{"old", "new"} {
		require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleUser, Content: s}))
	}
	cur := r.sessions.Current()
	_, cmd := r.app.handleCompactCommand([]string{"--keep", "1"})
	msg := waitCompactDone(t, runTeaCmdAsync(cmd), testwait.Timeout(5*time.Second))
	require.ErrorContains(t, msg.err, "length")
	require.NoError(t, r.reg.SetActive("fake", "fake-model"))
	r.app.handleCompactDone(msg)
	after, err := r.sessions.Load(cur.ID)
	require.NoError(t, err)
	require.Equal(t, cur.Messages, after.Messages)
	require.Equal(t, 60, after.TokenUsage.ContextTokens)
	require.Len(t, after.ContextSamples, 1)
	require.InDelta(t, 0.00001310, after.Cost.TotalUSD, 1e-12)
	require.InDelta(t, after.Cost.TotalUSD, r.tracker.SessionCost(cur.ID), 1e-12)
}

func TestSubQSummarySessionSwitch(t *testing.T) {
	r := savantRig(t, func(w http.ResponseWriter, req *http.Request) {
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"summary\"},\"finish_reason\":\"stop\"}],\"usage\":%s}\n\ndata: [DONE]\n\n", summaryReceipt)
	})
	for _, s := range []string{"old", "new"} {
		require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleUser, Content: s}))
	}
	before := r.sessions.Current()
	_, cmd := r.app.handleCompactCommand([]string{"--keep", "1"})
	msg := waitCompactDone(t, runTeaCmdAsync(cmd), testwait.Timeout(5*time.Second))
	require.NoError(t, msg.err)
	_, err := r.sessions.New("fake", "fake-model")
	require.NoError(t, err)
	r.app.handleCompactDone(msg)
	require.Zero(t, r.sessions.Current().Cost.TotalUSD)
	cur, err := r.sessions.Load(before.ID)
	require.NoError(t, err)
	require.Equal(t, before.Messages, cur.Messages)
	require.InDelta(t, 0.00001310, cur.Cost.TotalUSD, 1e-12)
	require.InDelta(t, 0.00001310, r.tracker.SessionCost(before.ID), 1e-12)
}

func TestSubQTUIJobSwitchCompactReload(t *testing.T) {
	started := make(chan struct{})
	resume := make(chan struct{})
	var posts atomic.Int32
	r := savantRig(t, func(w http.ResponseWriter, req *http.Request) {
		var b map[string]any
		if err := json.NewDecoder(req.Body).Decode(&b); err != nil {
			t.Error(err)
			return
		}
		n := posts.Add(1)
		delta := `{"content":"answer"}`
		finish := "stop"
		if n <= 2 {
			if b["reasoning_effort"] != "high" || b["model"] != subq.DefaultModel {
				t.Error("job no longer bound to spawn settings")
			}
		} else if b["reasoning_effort"] != "max" || b["model"] != subq.LatestModel {
			t.Error("wrong foreground settings")
		}
		switch n {
		case 1:
			close(started)
			select {
			case <-resume:
			case <-req.Context().Done():
				return
			}
			fallthrough
		case 3:
			delta = `{"content":"Checking","tool_calls":[{"index":0,"id":"d","function":{"name":"list_directory","arguments":"{}"}}]}`
			finish = "tool_calls"
		case 2, 4:
			if !strings.Contains(fmt.Sprint(b["messages"]), "tool_call_id:d") {
				t.Error("missing tool result")
			}
		case 5:
			delta = `{"content":"short summary"}`
		default:
			t.Error("unexpected extra generation")
			w.WriteHeader(400)
			return
		}
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":%s,\"finish_reason\":%q}],\"usage\":%s}\n\ndata: [DONE]\n\n", delta, finish, summaryReceipt)
	})
	timeout := testwait.Timeout(6 * time.Second)
	mgr := wireJobsManagerForSlashTest(t, r)
	defer func() { require.NoError(t, mgr.Shutdown(timeout)) }()
	j, problem := mgr.Spawn(jobs.SpawnRequest{Prompt: "inspect", Provider: subq.Slug, Model: subq.DefaultModel})
	require.Nil(t, problem)
	select {
	case <-started:
	case <-time.After(timeout):
		t.Fatal("job did not start")
	}
	r.app.handleEffortCommand([]string{"max"})
	require.NoError(t, r.reg.SetActive("fake", "fake-model"))
	close(resume)
	result, ok := mgr.WaitForJob(j.ID, timeout)
	require.True(t, ok)
	require.Equal(t, jobs.StateCompleted, result.State, result.Error)
	require.Equal(t, subq.DefaultModel, result.Model)
	require.Equal(t, subq.Slug, result.Provider)
	require.Equal(t, 80, result.InputTokens)
	require.InDelta(t, 0.0000262, r.tracker.SessionCost(result.SessionID), 1e-12)
	r.prov.pricing = func(string) (float64, float64) { return 1, 2 }
	r.prov.turns = [][]provider.StreamEvent{{{Type: provider.EventTextDelta, TextDelta: "other"}, {Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 2}}}}
	turn := func() {
		_, cmd := r.app.startTurn("inspect", true)
		newDrainPump(t, r.app, cmd).RunUntil(timeout, func() bool { return !r.app.streaming })
		require.False(t, r.app.streaming)
		require.False(t, r.app.turnFailed, convText(r.app))
	}
	turn()
	require.NoError(t, r.reg.SetActive(subq.Slug, subq.LatestModel))
	turn()
	_, cmd := r.app.handleCompactCommand([]string{"--keep", "1"})
	msg := waitCompactDone(t, runTeaCmdAsync(cmd), timeout)
	require.NoError(t, msg.err)
	r.app.handleCompactDone(msg)
	cur, err := r.sessions.Load(r.sessions.Current().ID)
	require.NoError(t, err)
	require.Contains(t, cur.Messages[0].Content, "short summary")
	require.Equal(t, 121, cur.TokenUsage.TotalInput)
	require.Equal(t, 62, cur.TokenUsage.TotalOutput)
	require.InDelta(t, 0.00004430, cur.Cost.TotalUSD, 1e-12)
	require.InDelta(t, cur.Cost.TotalUSD, r.tracker.SessionCost(cur.ID), 1e-12)
	tally, err := cost.Load(filepath.Join(r.tmp, "receipts.json"))
	require.NoError(t, err)
	require.Len(t, tally.Sessions[cur.ID].UsageByModel, 2)
	require.Equal(t, subq.LatestModel, tally.Sessions[cur.ID].UsageByModel[1].Model)
	require.EqualValues(t, 5, posts.Load())
}

func TestSubQAutoCompactProjection(t *testing.T) {
	var calls atomic.Int32
	r := savantRig(t, func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		if calls.Add(1) > 2 {
			t.Error("unbounded compaction")
			w.WriteHeader(400)
			return
		}
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"summary\"},\"finish_reason\":\"stop\"}],\"usage\":%s}\n\ndata: [DONE]\n\n", summaryReceipt)
	})
	large := strings.Repeat("x", 9_600_000)
	require.False(t, r.app.shouldAutoCompact(large))
	for i := 0; i < defaultCompactKeep+2; i++ {
		require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleAssistant, Content: "ok", Reasoning: "omitted"}))
	}
	require.NoError(t, r.sessions.SetContextTokens(3_999_999))
	require.False(t, r.app.shouldAutoCompact("small"))
	// A summary cannot make a single oversized new prompt fit.
	require.False(t, r.app.shouldAutoCompact(strings.Repeat("abc ", 3_000_000)+"THEEND"))
	require.True(t, r.app.shouldAutoCompact(large))
	r.app.contextMgr = agent.NewContextManager(90)
	require.False(t, r.app.shouldAutoCompact(large))
	r.app.contextMgr = agent.NewContextManager(80)
	// The large pending turn survives one summary even if still above threshold.
	_, cmd := r.app.startTurnWith(turnOptions{text: large, display: "large", emitUser: true})
	newDrainPump(t, r.app, cmd).RunUntil(testwait.Timeout(35*time.Second), func() bool { return !r.app.streaming })
	require.False(t, r.app.streaming)
	require.False(t, r.app.turnFailed)
	require.EqualValues(t, 2, calls.Load())
	msgs := r.sessions.Current().Messages
	require.True(t, msgs[len(msgs)-2].Content == large)
}
