package subq

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

const validAnswer = `data: {"choices":[{"delta":{"content":"answer"},"finish_reason":"stop"}]}

data: [DONE]

`
const golden = `{"prompt_tokens":40,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":10},"completion_tokens_details":{"reasoning_tokens":12}}`

func fastRetry(t *testing.T) {
	prev := provider.ConfiguredRetry()
	t.Cleanup(func() { provider.SetConfiguredRetry(prev) })
	provider.SetConfiguredRetry(provider.RetryConfig{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: 5 * time.Millisecond})
}

func TestSubQStrictTerminal(t *testing.T) {
	answer := strings.Split(validAnswer, "data: [DONE]")[0]
	receipt := func(data string) string { return "data: {\"choices\":[],\"usage\":" + data + "}\n\n" }
	end := "data: [DONE]\n\n"
	invalid := map[string]string{
		"finish":    `data: {"choices":[{"delta":{"content":"x"}}]}` + "\n\n" + end,
		"blank":     strings.Replace(validAnswer, "answer", "  ", 1),
		"extra":     answer + answer + end,
		"unknown":   strings.Replace(validAnswer, "stop", "other", 1),
		"after":     answer + `data: {"choices":[{"delta":{"content":"more"}}]}` + "\n\n" + end,
		"choices":   strings.Replace(validAnswer, `[{"delta"`, `[{"index":1},{"delta"`, 1),
		"eof":       answer + receipt(golden),
		"conflict":  answer + receipt(golden) + receipt(`{"prompt_tokens":41,"completion_tokens":20}`) + end,
		"invalid":   answer + "data: {invalid}\n\n" + end,
		"oversized": "data: " + strings.Repeat("x", 1<<20) + "\n\n" + end,
	}
	for name, v := range map[string]string{
		"negative":       `{"prompt_tokens":-1,"completion_tokens":1}`,
		"negativeOutput": `{"prompt_tokens":2,"completion_tokens":-1}`,
		"duplicateCount": `{"prompt_tokens":2,"prompt_tokens":4,"completion_tokens":1}`,
		"noInput":        `{"completion_tokens":3}`, "noOutput": `{"prompt_tokens":44}`,
		"fraction": `{"prompt_tokens":1.2,"completion_tokens":3}`,
		"above":    `{"prompt_tokens":3999981,"completion_tokens":20}`,
		"overflow": `{"prompt_tokens":9223372036854775807,"completion_tokens":20}`,
		"cache":    strings.Replace(golden, ":10", ":41", 1), "reason": strings.Replace(golden, ":12", ":21", 1),
		"total":      `{"prompt_tokens":4,"completion_tokens":2,"total_tokens":7}`,
		"nullSubset": strings.Replace(golden, ":10", ":null", 1),
	} {
		invalid[name] = answer + receipt(v) + end
	}
	invalid["nullChoice"] = strings.Replace(validAnswer, `{"delta"`, `{"index":null,"delta"`, 1)
	invalid["duplicateUsage"] = answer + `data: {"usage":{"prompt_tokens":1,"completion_tokens":2},"usage":{"prompt_tokens":2,"completion_tokens":1}}` + "\n\n" + end
	for name, data := range invalid {
		t.Run(name, func(t *testing.T) {
			p := mock(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, data) })
			events := collect(t, p, request())
			ev := events[len(events)-1]
			require.Equal(t, provider.EventError, ev.Type)
			require.Nil(t, ev.Usage)
		})
	}
	for _, v := range []string{golden, `{"prompt_tokens":0,"completion_tokens":0}`} {
		p := mock(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, strings.ReplaceAll(": comment\n\n"+answer+receipt(v)+receipt(v)+end, "\n", "\r\n"))
		})
		events := collect(t, p, request())
		ev := events[len(events)-1]
		require.Equal(t, provider.EventDone, ev.Type)
		require.NotNil(t, ev.Usage)
	}
}

func TestSubQNoReplay(t *testing.T) {
	fastRetry(t)
	for _, status := range []int{0, 400, 401, 402, 403, 404, 408, 429, 500, 502, 503, 504, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var count atomic.Int32
			p := mock(t, func(w http.ResponseWriter, r *http.Request) {
				_, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				count.Add(1)
				if status == 0 {
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					_ = conn.Close()
					return
				}
				w.WriteHeader(status)
				if status == 429 {
					_, _ = io.WriteString(w, `{"error":{"code":"insufficient_quota"}}`)
				}
				if status == 200 {
					_, _ = io.WriteString(w, strings.Split(validAnswer, "data: [DONE]")[0])
				}
			})
			ch, err := p.ChatCompletion(t.Context(), request())
			if err == nil {
				for e := range ch {
					require.Nil(t, e.Usage)
					if e.Error != nil {
						err = e.Error
					}
				}
			}
			require.Error(t, err)
			require.EqualValues(t, 1, count.Load())
			if status == 0 || status >= 500 {
				require.ErrorContains(t, err, "uncertain")
			}
		})
	}
	var redirected atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1) }))
	defer other.Close()
	p := mock(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	})
	_, listErr := p.ListModels(t.Context())
	require.Error(t, listErr)
	require.Error(t, p.ValidateKey(t.Context(), "test"))
	_, err := p.ChatCompletion(t.Context(), request())
	require.Error(t, err)
	require.Zero(t, redirected.Load())
}

func TestSubQHTTP2NegotiationAndNoReplay(t *testing.T) {
	for _, reset := range []bool{false, true} {
		name := "complete stream"
		if reset {
			name = "refused stream after receiving the POST"
		}
		t.Run(name, func(t *testing.T) {
			type connKey struct{}
			var posts atomic.Int32
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.ProtoMajor != 2 {
					t.Errorf("protocol = %s, want HTTP/2", r.Proto)
					return
				}
				if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					t.Error(err)
					return
				}
				if posts.Add(1) == 1 && reset {
					// RST_STREAM for stream 1, with the retryable REFUSED_STREAM
					// code. The connection is live and has read the whole POST.
					frame := []byte{0, 0, 4, 3, 0, 0, 0, 0, 1, 0, 0, 0, 7}
					if _, err := r.Context().Value(connKey{}).(net.Conn).Write(frame); err != nil {
						t.Error(err)
					}
					<-r.Context().Done()
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				answer, _, _ := strings.Cut(validAnswer, "data: [DONE]")
				_, _ = fmt.Fprintf(w, "%sdata: {\"choices\":[],\"usage\":%s}\n\ndata: [DONE]\n\n", answer, golden)
			}))
			srv.Config.ConnContext = func(ctx context.Context, conn net.Conn) context.Context {
				return context.WithValue(ctx, connKey{}, conn)
			}
			srv.EnableHTTP2 = true
			srv.TLS = &tls.Config{NextProtos: []string{"h2"}}
			srv.StartTLS()
			t.Cleanup(srv.Close)

			p := NewWithBaseURL(srv.URL+"/v1", testKey)
			transport := p.client.HTTPClient.Transport.(*http.Transport)
			transport.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			ch, err := p.ChatCompletion(ctx, request())
			if reset {
				require.ErrorContains(t, err, "HTTP/2 response not received")
				require.ErrorContains(t, err, "delivery uncertain")
				require.NotErrorIs(t, err, context.DeadlineExceeded)
				require.Nil(t, ch)
			} else {
				require.NoError(t, err)
				var terminal provider.StreamEvent
				for event := range ch {
					terminal = event
				}
				require.Equal(t, provider.EventDone, terminal.Type)
				require.NotNil(t, terminal.Usage)
			}
			require.EqualValues(t, 1, posts.Load())
		})
	}
}

func TestSubQNegotiation(t *testing.T) {
	fastRetry(t)
	for _, tc := range []struct {
		status int
		reason string
		want   int
	}{
		{429, "busy", 3}, {429, `{"error":{"code":"rate_limit_exceeded"}}`, 3}, {529, "overload", 3},
		{400, `{"error":{"code":"unsupported_parameter","param":"stream_options"}}`, 2},
		{400, `{"error":{"code":"unsupported_parameter","param":"stream_options.include_usage"}}`, 2},
		{400, `{"error":{"message":"unsupported_parameter stream_options"}}`, 1},
		{400, `{"error":{"code":"unsupported_parameter","param":"stream_options.other"}}`, 1},
		{400, `{"error":{"Code":"unsupported_parameter","param":"stream_options"}}`, 1},
		{400, `{"choices":[{}],"error":{"code":"unsupported_parameter","param":"stream_options"}}`, 1},
		{400, `{"error":{"code":"unsupported_parameter","param":"bad","param":"stream_options"}}`, 1},
		{429, `{"error":{"code":"billing_limit"}}`, 1},
		{529, `{"error":{"code":"quota_exceeded"}}`, 1},
		{429, "data: partial\n\n", 1},
		{529, `{"choices":[{"delta":{"content":"partial"}}]}`, 1},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			bodies := make(chan map[string]any, 5)
			p := mock(t, func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				bodies <- body
				w.Header().Set("Retry-After", "999999999999999999999999")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.reason)
			})
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			_, err := p.ChatCompletion(ctx, request())
			require.Error(t, err)
			require.Len(t, bodies, tc.want)
			first := <-bodies
			require.Contains(t, first, "stream_options")
			if tc.status == 400 {
				delete(first, "stream_options")
			}
			for len(bodies) > 0 {
				require.Equal(t, first, <-bodies)
			}
		})
	}
}

func TestSubQSharedWindowRefusal(t *testing.T) {
	var posts atomic.Int32
	p := mock(t, func(w http.ResponseWriter, r *http.Request) { posts.Add(1); _, _ = io.WriteString(w, validAnswer) })
	req := request()
	req.Messages[0].Content = strings.Repeat("abc ", 3000000) + "THEEND"
	require.Len(t, req.Messages[0].Content, 12000006)
	ch, err := p.ChatCompletion(t.Context(), req)
	if err == nil {
		for range ch {
		}
	}
	require.ErrorContains(t, err, "estimate")
	require.Zero(t, posts.Load())
}

func TestSubQRetryBoundary(t *testing.T) {
	fastRetry(t)
	for _, status := range []int{429, 529} {
		for _, hint := range []string{"", "1", time.Now().UTC().Add(48 * time.Hour).Format(http.TimeFormat), "garbage"} {
			var posts atomic.Int32
			p := mock(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if posts.Add(1) == 1 {
					w.Header().Set("Retry-After", hint)
					w.WriteHeader(status)
					return
				}
				_, _ = io.WriteString(w, validAnswer)
			})
			ev := collect(t, p, request())
			require.Equal(t, provider.EventDone, ev[len(ev)-1].Type)
			require.EqualValues(t, 2, posts.Load())
		}
	}
	var calls, dials atomic.Int32
	p := mock(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); _, _ = io.WriteString(w, validAnswer) })
	tr := p.client.HTTPClient.Transport.(*http.Transport)
	original := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if dials.Add(1) < 3 {
			return nil, &net.OpError{Op: "dial", Err: errors.New("refused")}
		}
		return original(ctx, network, addr)
	}
	collect(t, p, request())
	require.EqualValues(t, 3, dials.Load())
	require.EqualValues(t, 1, calls.Load())

	provider.SetConfiguredRetry(provider.RetryConfig{MaxAttempts: 3, BaseDelay: 8 * time.Second})
	seen := make(chan struct{}, 3)
	p = mock(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(429)
		w.(http.Flusher).Flush()
		seen <- struct{}{}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := p.ChatCompletion(ctx, request()); result <- err }()
	select {
	case <-seen:
	case <-time.After(2 * time.Second):
		t.Fatal("no attempt")
	}
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case err := <-result:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("backoff ignored cancellation")
	}
	require.Empty(t, seen)
}

func TestSubQOptionScope(t *testing.T) {
	fastRetry(t)
	// First request negotiates, the next request and another model both
	// re-probe. Transient retries share one ceiling with the compatibility send.
	for _, sequence := range [][]int{{400, 200, 200, 200}, {429, 400, 529}, {400, 502}, {400, 400}} {
		var n atomic.Int32
		p := mock(t, func(w http.ResponseWriter, r *http.Request) {
			var b map[string]any
			if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
				t.Error(err)
				return
			}
			i := int(n.Add(1)) - 1
			if i >= len(sequence) {
				t.Error("attempt limit exceeded")
				w.WriteHeader(400)
				return
			}
			_, has := b["stream_options"]
			if has == (i > 0 && sequence[i-1] == 400) {
				t.Error("usage option escaped request scope")
			}
			w.WriteHeader(sequence[i])
			switch sequence[i] {
			case 200:
				_, _ = io.WriteString(w, validAnswer)
			case 400:
				_, _ = io.WriteString(w, `{"error":{"code":"unsupported_parameter","param":"stream_options"}}`)
			}
		})
		if len(sequence) == 4 {
			for _, id := range []string{DefaultModel, DefaultModel, LatestModel} {
				req := request()
				req.Model = id
				events := collect(t, p, req)
				last := events[len(events)-1]
				require.Equal(t, provider.EventDone, last.Type)
				require.Nil(t, last.Usage)
			}
		} else {
			_, err := p.ChatCompletion(t.Context(), request())
			require.Error(t, err)
		}
		require.EqualValues(t, len(sequence), n.Load())
	}
}

func TestSubQFlowControl(t *testing.T) {
	for _, abort := range []bool{false, true} {
		closed := make(chan struct{})
		p := mock(t, func(w http.ResponseWriter, r *http.Request) {
			defer close(closed)
			_, _ = io.Copy(io.Discard, r.Body)
			for i := 0; i < 40; i++ {
				_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"more"}}]}`+"\n\n")
			}
			w.(http.Flusher).Flush()
			if abort {
				select {
				case <-r.Context().Done():
				case <-time.After(5 * time.Second):
					t.Error("handler still running")
				}
				return
			}
			_, _ = io.WriteString(w, validAnswer)
		})
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		ch, err := p.ChatCompletion(ctx, request())
		require.NoError(t, err)
		require.Eventually(t, func() bool { return len(ch) == cap(ch) }, 2*time.Second, time.Millisecond)
		if abort {
			cancel()
			select {
			case <-closed:
			case <-time.After(3 * time.Second):
				t.Fatal("full channel blocked cancellation")
			}
		}
		var answer string
		done := false
		for e := range ch {
			if !abort {
				time.Sleep(time.Millisecond)
			}
			answer += e.TextDelta
			done = done || e.Type == provider.EventDone
		}
		cancel()
		require.Equal(t, !abort, done)
		if !abort {
			require.Equal(t, strings.Repeat("more", 40)+"answer", answer)
		}
	}
}

func TestSubQBoundedBatch(t *testing.T) {
	start := `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"lookup","arguments":"{\"x\":\""}}]}}]}` + "\n\n"
	part := `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"` + strings.Repeat("x", 512<<10) + `"}}]}}]}` + "\n\n"
	end := `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"}"}}]},"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n"
	for _, stream := range []string{start + strings.Repeat(part, 9) + end, strings.TrimSuffix(start, "\n") + end} {
		p := mock(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, stream) })
		req := request()
		req.Tools = []provider.ToolDefinition{{Name: "lookup"}}
		events := collect(t, p, req)
		for _, ev := range events {
			require.Nil(t, ev.ToolCall)
		}
		require.Equal(t, provider.EventError, events[len(events)-1].Type)
	}
}

func TestSubQWindowAndRateVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/savant-v1.json")
	require.NoError(t, err)
	var fixture struct {
		Request map[string]any
		Cases   []struct {
			Usage  json.RawMessage
			Tokens int
			USD    float64
		}
	}
	require.NoError(t, json.Unmarshal(raw, &fixture))
	require.Len(t, fixture.Cases, 2)
	for _, tc := range fixture.Cases {
		p := mock(t, func(w http.ResponseWriter, r *http.Request) {
			var b map[string]any
			if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
				t.Error(err)
				return
			}
			if b["prompt_cache_key"] == nil {
				t.Error("missing affinity")
			}
			delete(b, "prompt_cache_key")
			data, _ := json.Marshal(b)
			expected, _ := json.Marshal(fixture.Request)
			if string(data) != string(expected) {
				t.Errorf("unexpected request %s", data)
			}
			_, _ = io.WriteString(w, strings.Replace(validAnswer, "data: [DONE]", "data: {\"usage\":"+string(tc.Usage)+"}\n\ndata: [DONE]", 1))
		})
		ev := collect(t, p, request())
		last := ev[len(ev)-1]
		u := last.Usage
		require.Equal(t, provider.EventDone, last.Type)
		require.NotNil(t, u)
		require.Equal(t, tc.Tokens, u.InputTokens+u.OutputTokens)
		in, out := p.Pricing(DefaultModel)
		read, write := p.CacheMultipliers(DefaultModel)
		require.InDelta(t, tc.USD, provider.EstimateCost(u.InputTokens, u.OutputTokens, u.CacheReadInputTokens, 0, in, out, read, write), 1e-12)
	}
	var posts atomic.Int32
	p := mock(t, func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Error(err)
			return
		}
		if b["max_tokens"] == nil || b["max_completion_tokens"] != nil {
			t.Error("wrong output cap")
		}
		posts.Add(1)
		_, _ = io.WriteString(w, validAnswer)
	})
	req := request()
	req.MaxTokens = 3_999_000
	estimate, err := p.EstimateInput(req)
	require.NoError(t, err)
	req.MaxTokens = contextWindow - estimate
	collect(t, p, req)
	req.MaxTokens--
	collect(t, p, req)
	req.MaxTokens += 2
	_, err = p.ChatCompletion(t.Context(), req)
	require.ErrorContains(t, err, "estimate")
	req.MaxTokens = 0
	req.Tools = []provider.ToolDefinition{{Name: "big", Description: strings.Repeat("\u754c", 2_700_000)}}
	_, err = p.ChatCompletion(t.Context(), req)
	require.ErrorContains(t, err, "estimate")
	require.EqualValues(t, 2, posts.Load())
}
