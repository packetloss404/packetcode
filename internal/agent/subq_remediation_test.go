package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/cost"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/openaicompat"
	"github.com/packetcode/packetcode/internal/provider/subq"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/tools"
)

const savantReceipt = `{"prompt_tokens":40,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":10},"completion_tokens_details":{"reasoning_tokens":12}}`
const goodCall = `{"index":0,"id":"a","type":"function","function":{"name":"lookup","arguments":"{}"}}`

func savantBatch(calls, finish, usage string) string {
	if usage != "" {
		usage = "data: {\"choices\":[],\"usage\":" + usage + "}\n\n"
	}
	return fmt.Sprintf("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Checking\",\"tool_calls\":[%s]},\"finish_reason\":%q}]}\n\n%sdata: [DONE]\n\n", calls, finish, usage)
}

type subQApprover struct{ n int }

func (s *subQApprover) Approve(ctx context.Context, req ApprovalRequest) ApprovalDecision {
	s.n++
	return AutoApprove().Approve(ctx, req)
}

func TestSubQRejectWholeBatch(t *testing.T) {
	second := strings.Replace(strings.Replace(goodCall, `"index":0`, `"index":1`, 1), `"a"`, `"b"`, 1)
	invalid := map[string]string{
		"duplicate":        goodCall + "," + strings.Replace(second, `"b"`, `"a"`, 1),
		"blankID":          strings.Replace(goodCall, `"a"`, `" "`, 1),
		"conflict":         goodCall + `,{"index":0,"id":"b"}`,
		"missingIndex":     strings.Replace(goodCall, `"index":0,`, "", 1),
		"missingID":        strings.Replace(goodCall, `"id":"a",`, "", 1),
		"duplicateField":   strings.Replace(goodCall, `"id":"a"`, `"id":"b","id":"a"`, 1),
		"duplicateName":    strings.Replace(goodCall, `"name":"lookup"`, `"name":"no","name":"lookup"`, 1),
		"negative":         strings.Replace(goodCall, ":0", ":-1", 1),
		"sparse":           strings.Replace(goodCall, ":0", ":5", 1),
		"missingArguments": strings.Replace(goodCall, `,"arguments":"{}"`, "", 1),
		"unknown":          strings.Replace(goodCall, "lookup", "not_offered", 1),
		"wrongType":        strings.Replace(goodCall, `"type":"function"`, `"type":"other"`, 1),
		"secondBroken":     goodCall + "," + strings.Replace(second, "{}", "{", 1),
		"mismatch":         goodCall,
	}
	for name, v := range map[string]string{"empty": `""`, "space": `" "`, "null": `null`, "jsonNull": `"null"`, "scalar": `"1"`, "array": `"[]"`, "broken": `"{"`, "reflected": `"{\"k\":\"fake-local-key\"}"`} {
		invalid[name] = strings.Replace(goodCall, `"{}"`, v, 1)
	}
	for name, calls := range invalid {
		t.Run(name, func(t *testing.T) {
			var posts atomic.Int32
			tool := &recordingTool{name: "lookup", approval: true}
			a, sm := subQAgent(t, func(w http.ResponseWriter, r *http.Request) {
				if posts.Add(1) != 1 {
					w.WriteHeader(400)
					return
				}
				finish := "tool_calls"
				if name == "mismatch" {
					finish = "stop"
				}
				_, _ = io.WriteString(w, savantBatch(calls, finish, savantReceipt))
			}, tool)
			approvals := &subQApprover{}
			a.SetApprover(approvals)
			events := collect(a.Run(t.Context(), "test"))
			require.Equal(t, EventError, events[len(events)-1].Type)
			receipts := 0
			for _, e := range events {
				require.NotEqual(t, EventToolCallProposed, e.Type)
				require.NotEqual(t, EventToolCallApproved, e.Type)
				require.NotContains(t, fmt.Sprint(e), "fake-local-key")
				if e.Type == EventUsageUpdate {
					receipts++
				}
			}
			require.Zero(t, approvals.n)
			require.Zero(t, tool.executed)
			require.EqualValues(t, 1, posts.Load())
			require.Len(t, sm.Current().Messages, 1)
			require.Equal(t, 1, receipts)
			require.Equal(t, 60, sm.Current().TokenUsage.ContextTokens)
			require.InDelta(t, 0.00001310, sm.Current().Cost.TotalUSD, 1e-12)
		})
	}
}

func TestSubQBudgetMissingReceipt(t *testing.T) {
	var posts atomic.Int32
	tool := &recordingTool{name: "lookup"}
	a, _ := subQAgent(t, func(w http.ResponseWriter, r *http.Request) {
		if posts.Add(1) > 1 {
			w.WriteHeader(400)
			return
		}
		_, _ = io.WriteString(w, savantBatch(goodCall, "tool_calls", ""))
	}, tool)
	a.tokenBudget = 1
	events := collect(a.Run(t.Context(), "test"))
	require.EqualValues(t, 1, posts.Load())
	require.Zero(t, tool.executed)
	require.ErrorContains(t, events[len(events)-1].Error, "usage")
}

func TestSubQSavantInterleavedReplay(t *testing.T) {
	var posts atomic.Int32
	bodies := make(chan map[string]any, 3)
	tool := &recordingTool{name: "lookup"}
	a, sm := subQAgent(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		bodies <- body
		if posts.Add(1) == 1 {
			data, err := os.ReadFile("../provider/subq/testdata/savant-tools-v1.sse")
			if err != nil {
				t.Error(err)
				return
			}
			for _, b := range data {
				_, _ = w.Write([]byte{b})
				w.(http.Flusher).Flush()
			}
			return
		}
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"complete\"},\"finish_reason\":\"stop\"}],\"usage\":%s}\n\ndata: [DONE]\n\n", savantReceipt)
	}, tool)
	other := &recordingTool{name: "look"}
	a.toolRegistry.Register(other)
	tracker, err := cost.NewTracker(filepath.Join(t.TempDir(), "ledger.json"), func(string, string) (float64, float64) { return .10, .50 })
	require.NoError(t, err)
	tracker.SetCacheRates(func(string, string) (float64, float64) { return .1, 1 })
	a.costTracker = tracker
	for _, ev := range collect(a.Run(t.Context(), "hello")) {
		require.NoError(t, ev.Error)
	}
	require.EqualValues(t, 1, other.executed)
	require.EqualValues(t, 1, tool.executed)
	require.JSONEq(t, `{"key":"\ud83c\udf3f"}`, string(tool.lastInput))
	require.EqualValues(t, 2, posts.Load())
	first, second := <-bodies, <-bodies
	cur, err := sm.Load(sm.Current().ID)
	require.NoError(t, err)
	require.Equal(t, "Checking", cur.Messages[1].Content)
	require.Equal(t, "a", cur.Messages[2].ToolCallID)
	require.Equal(t, "b", cur.Messages[3].ToolCallID)
	require.Equal(t, 60, cur.TokenUsage.ContextTokens)
	require.Equal(t, 80, cur.TokenUsage.TotalInput)
	require.InDelta(t, 0.00002620, cur.Cost.TotalUSD, 1e-12)
	require.InDelta(t, cur.Cost.TotalUSD, tracker.SessionCost(cur.ID), 1e-12)
	for _, ev := range collect(a.Run(t.Context(), "after reload")) {
		require.NoError(t, ev.Error)
	}
	for _, body := range []map[string]any{second, <-bodies} {
		require.Equal(t, first["tools"], body["tools"])
		require.Equal(t, first["prompt_cache_key"], body["prompt_cache_key"])
		require.NotContains(t, fmt.Sprint(body), "synthetic reasoning")
		msgs := body["messages"].([]any)
		pre := msgs[1].(map[string]any)
		require.Equal(t, "Checking", pre["content"])
		require.Equal(t, "a", pre["tool_calls"].([]any)[0].(map[string]any)["id"])
		require.Equal(t, "a", msgs[2].(map[string]any)["tool_call_id"])
		require.Equal(t, "b", msgs[3].(map[string]any)["tool_call_id"])
	}
}

func TestSubQSummaryLengthReceipt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}],\"usage\":%s}\n\ndata: [DONE]\n\n", savantReceipt)
	}))
	defer srv.Close()
	msgs := []provider.Message{{Role: provider.RoleUser, Content: "old"}, {Role: provider.RoleAssistant, Content: "recent"}}
	_, usage, err := NewContextManager(80).CompactWithUsage(t.Context(), subq.NewWithBaseURL(srv.URL, "fake"), subq.DefaultModel, msgs, 1)
	require.Error(t, err)
	require.NotNil(t, usage)
	require.Equal(t, 40, usage.InputTokens)
}

func TestSubQReceiptPersistence(t *testing.T) {
	for _, fail := range []string{"session", "ledger", "neither"} {
		t.Run(fail, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "sessions")
			sm := session.NewManager(dir)
			cur, err := sm.New(subq.Slug, subq.DefaultModel)
			require.NoError(t, err)
			path := filepath.Join(t.TempDir(), "tally.json")
			tracker, err := cost.NewTracker(path, func(string, string) (float64, float64) { return .1, .5 })
			require.NoError(t, err)
			tracker.SetCacheRates(func(string, string) (float64, float64) { return .1, 1 })
			var requests atomic.Int32
			tool := &recordingTool{name: "lookup"}
			a, _ := subQAgent(t, func(w http.ResponseWriter, r *http.Request) {
				n := requests.Add(1)
				switch fail {
				case "session":
					if err := os.Rename(dir, dir+".saved"); err != nil {
						t.Error(err)
					}
					if err := os.WriteFile(dir, []byte("blocked"), 0600); err != nil {
						t.Error(err)
					}
				case "ledger":
					if err := os.Mkdir(path, 0700); err != nil {
						t.Error(err)
					}
				}
				if n <= 2 {
					_, _ = io.WriteString(w, savantBatch(strings.Replace(goodCall, `"a"`, fmt.Sprintf(`"a%d"`, n), 1), "tool_calls", savantReceipt))
				} else {
					_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":0,"completion_tokens":0}}`+"\n\ndata: [DONE]\n\n")
				}
			}, tool)
			a.session = sm
			a.costTracker = tracker
			events := collect(a.Run(t.Context(), "run"))
			count := 0
			for _, ev := range events {
				if ev.Type == EventUsageUpdate {
					count++
				}
			}
			if fail != "neither" {
				require.ErrorContains(t, events[len(events)-1].Error, "persist usage")
				require.Equal(t, 1, count)
				require.Zero(t, tool.executed)
				require.InDelta(t, 0.00001310, tracker.SessionCost(cur.ID), 1e-12)
				require.InDelta(t, 0.00001310, sm.Current().Cost.TotalUSD, 1e-12)
				return
			}
			require.Equal(t, EventDone, events[len(events)-1].Type)
			require.Equal(t, 3, count)
			require.EqualValues(t, 2, tool.executed)
			require.InDelta(t, 0.00002620, tracker.SessionCost(cur.ID), 1e-12)
			cur, err = sm.Load(cur.ID)
			require.NoError(t, err)
			require.Len(t, cur.ContextSamples, 3)
			require.Zero(t, cur.TokenUsage.ContextTokens)
			require.False(t, cur.TokenUsage.ContextEstimated)
			require.Zero(t, cur.TokenUsage.UnconfirmedRequests)
		})
	}
}

func TestSubQInterruptedLiability(t *testing.T) {
	for _, mode := range []string{"cancel", "eof", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			var n atomic.Int32
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a, sm := subQAgent(t, func(w http.ResponseWriter, r *http.Request) {
				n.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"incomplete"},"finish_reason":"stop"}]}`+"\n\n")
				if mode == "unknown" {
					_, _ = io.WriteString(w, "data: [DONE]\n\n")
					return
				}
				_, _ = fmt.Fprintf(w, "data: {\"usage\":%s}\n\n", savantReceipt)
				if mode == "cancel" {
					w.(http.Flusher).Flush()
					cancel()
					<-r.Context().Done()
				}
			}, &recordingTool{name: "lookup"})
			events := collect(a.Run(ctx, "input"))
			last := events[len(events)-1]
			if mode == "unknown" {
				require.Equal(t, EventDone, last.Type)
			} else {
				require.Equal(t, EventError, last.Type)
				require.Len(t, sm.Current().Messages, 1)
			}
			cur, err := sm.Load(sm.Current().ID)
			require.NoError(t, err)
			require.Equal(t, 1, cur.TokenUsage.UnconfirmedRequests)
			require.Zero(t, cur.Cost.TotalUSD)
			require.Zero(t, cur.TokenUsage.TotalInput)
			a.tokenBudget = 1
			events = collect(a.Run(t.Context(), "next"))
			require.ErrorContains(t, events[len(events)-1].Error, "usage unconfirmed")
			require.EqualValues(t, 1, n.Load())
		})
	}
}

func TestSubQContinuationRefusal(t *testing.T) {
	var posts atomic.Int32
	tool := &recordingTool{name: "lookup", result: tools.ToolResult{Content: strings.Repeat("x", 5000) + "THEEND"}}
	a, sm := subQAgent(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if posts.Add(1) > 1 {
			w.WriteHeader(400)
			return
		}
		_, _ = io.WriteString(w, savantBatch(goodCall, "tool_calls", savantReceipt))
	}, tool)
	a.systemPrompt = strings.Repeat("x", 11_998_000)
	events := collect(a.Run(t.Context(), "intent"))
	require.ErrorContains(t, events[len(events)-1].Error, "estimate")
	require.EqualValues(t, 1, tool.executed)
	require.EqualValues(t, 1, posts.Load())
	cur, err := sm.Load(sm.Current().ID)
	require.NoError(t, err)
	require.Len(t, cur.Messages, 3)
	require.Equal(t, "intent", cur.Messages[0].Content)
	require.Equal(t, tool.result.Content, cur.Messages[2].Content)
	require.Equal(t, 60, cur.TokenUsage.ContextTokens)
	require.Zero(t, cur.TokenUsage.UnconfirmedRequests)
}

// Exercise storage and the wire codec separately from local estimate admission.
// Run each subtest in a fresh process to make Linux VmHWM comparable.
func TestSubQLargeRoundTrip(t *testing.T) {
	for name, n := range map[string]int{"control": 32, "large": 3000000} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			dir := t.TempDir()
			sm := session.NewManager(dir)
			cur, err := sm.New(subq.Slug, subq.DefaultModel)
			require.NoError(t, err)
			size := func() int64 {
				f, err := os.Stat(filepath.Join(dir, cur.ID+".json"))
				require.NoError(t, err)
				return f.Size()
			}
			before := size()
			prompt := strings.Repeat("abc ", n) + "THEEND"
			require.NoError(t, sm.AddMessage(provider.Message{Role: provider.RoleUser, Content: prompt}))
			cur, err = session.NewManager(dir).Load(cur.ID)
			require.NoError(t, err)
			require.True(t, cur.Messages[0].Content == prompt)
			wire, err := openaicompat.MarshalChatRequest(provider.ChatRequest{Model: subq.DefaultModel, Messages: cur.Messages})
			require.NoError(t, err)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct{ Messages []struct{ Content string } }
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) != 1 || body.Messages[0].Content != prompt {
					t.Error("wire payload changed")
					w.WriteHeader(400)
					return
				}
				w.WriteHeader(204)
			}))
			defer srv.Close()
			resp, err := srv.Client().Post(srv.URL+"/chat/completions", "application/json", bytes.NewReader(wire))
			require.NoError(t, err)
			_ = resp.Body.Close()
			require.Equal(t, 204, resp.StatusCode)
			peak := "unavailable"
			if b, err := os.ReadFile("/proc/self/status"); err == nil {
				for _, line := range strings.Split(string(b), "\n") {
					if strings.HasPrefix(line, "VmHWM:") {
						peak = line
					}
				}
			}
			t.Logf("payload=%d wire=%d disk_growth=%d elapsed=%s peak=%s", len(prompt), len(wire), size()-before, time.Since(start), peak)
		})
	}
}

func TestSubQSplitCredentialEcho(t *testing.T) {
	for _, mode := range []string{"text", "tool", "error", "http"} {
		t.Run(mode, func(t *testing.T) {
			tool := &recordingTool{name: "lookup"}
			a, sm := subQAgent(t, func(w http.ResponseWriter, r *http.Request) {
				if mode == "http" {
					w.WriteHeader(400)
					_, _ = io.WriteString(w, `{"error":{"message":"fake-`)
					w.(http.Flusher).Flush()
					_, _ = io.WriteString(w, `local-key"}}`)
					return
				}
				_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"echo fake-","reasoning":"thought fake-"}}]}`+"\n\n")
				if mode == "error" {
					_, _ = io.WriteString(w, `data: {"error":{"message":"local-key fake-local-key"}}`+"\n\ndata: [DONE]\n\n")
					return
				}
				if mode == "tool" {
					_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"lookup","arguments":"{\"key\":\"fake-"}}]}}]}`+"\n\n")
					_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"local-key\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
					return
				}
				_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"local-key safe","reasoning":"local-key separate"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			}, tool)
			events := collect(a.Run(t.Context(), "input"))
			var visible, reasoning strings.Builder
			for _, ev := range events {
				require.NotEqual(t, EventToolCallProposed, ev.Type)
				require.NotContains(t, fmt.Sprint(ev.Error), "fake-local-key")
				if ev.Type == EventReasoningDelta {
					reasoning.WriteString(ev.Text)
				}
				if ev.Type == EventTextDelta {
					visible.WriteString(ev.Text)
				}
			}
			require.NotContains(t, visible.String(), "fake-local-key")
			require.NotContains(t, reasoning.String(), "fake-local-key")
			require.NotContains(t, fmt.Sprint(sm.Current().Messages), "fake-local-key")
			require.Zero(t, tool.executed)
			if mode == "text" {
				require.Contains(t, visible.String(), "safe")
				require.Contains(t, reasoning.String(), "separate")
			} else {
				require.Equal(t, EventError, events[len(events)-1].Type)
			}
		})
	}
}
