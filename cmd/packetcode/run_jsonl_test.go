package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
)

func decodeRunProgress(t *testing.T, out string) []runProgressEvent {
	t.Helper()
	require.True(t, strings.HasSuffix(out, "\n"))
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	require.GreaterOrEqual(t, len(lines), 2)
	rows := make([]runProgressEvent, len(lines))
	var elapsed int64
	for i, line := range lines {
		require.True(t, json.Valid([]byte(line)), "line %d", i+1)
		decoder := json.NewDecoder(strings.NewReader(line))
		decoder.DisallowUnknownFields()
		require.NoError(t, decoder.Decode(&rows[i]))
		require.Equal(t, 1, rows[i].SchemaVersion)
		require.Equal(t, i+1, rows[i].Sequence)
		require.GreaterOrEqual(t, rows[i].ElapsedMS, elapsed)
		elapsed = rows[i].ElapsedMS
		if i != len(lines)-1 {
			require.NotEqual(t, "result", rows[i].Type)
			require.Nil(t, rows[i].Output)
			require.Nil(t, rows[i].ExitCode)
		}
	}
	require.Equal(t, "run.started", rows[0].Type)
	last := rows[len(rows)-1]
	require.Equal(t, "result", last.Type)
	require.NotNil(t, last.ExitCode)
	require.NotNil(t, last.OK)
	require.Equal(t, *last.ExitCode == 0, *last.OK)
	require.NotNil(t, last.Usage)
	return rows
}

func TestRunJSONLOrderedProgressAndRedaction(t *testing.T) {
	t.Setenv("PACKETCODE_FIXTURE_API_KEY", "fixture-credential")
	var stdout, stderr bytes.Buffer
	withRunExecutor(t, func(ctx context.Context, opts runCommandOptions, diagnostics io.Writer) (runResult, error) {
		require.Contains(t, stdout.String(), `"type":"run.started"`)
		require.NotNil(t, opts.Progress)
		require.False(t, opts.JSON)
		result := runResult{Provider: "test", Model: "model", SessionID: "sid"}
		require.NoError(t, opts.Progress.session(result))
		fmt.Fprintln(diagnostics, "warning: Bearer unknown-secret")
		call := provider.ToolCall{ID: "private-call-id", Name: "read_file", Arguments: `{"path":"private-path"}`}
		unknown := provider.ToolCall{Name: "server__private-name"}
		events := make(chan agent.AgentEvent, 20)
		events <- agent.AgentEvent{Type: agent.EventReasoningDelta, Text: "private-reasoning"}
		events <- agent.AgentEvent{Type: agent.EventTextDelta, Text: "private-preamble"}
		events <- agent.AgentEvent{Type: agent.EventUsageUpdate, Usage: provider.Usage{InputTokens: 11, OutputTokens: 5, CacheReadInputTokens: 7},
			Quote: &provider.Quote{USD: 0.25, Known: true, Source: "fixture-credential", Tier: "standard"}}
		events <- agent.AgentEvent{Type: agent.EventToolCallProposed, ToolCall: call}
		events <- agent.AgentEvent{Type: agent.EventToolCallApproved, ToolCall: call}
		events <- agent.AgentEvent{Type: agent.EventToolOutputChunk, Chunk: "private-command-output"}
		events <- agent.AgentEvent{Type: agent.EventToolCallExecuted, ToolCall: call,
			ToolResult: tools.ToolResult{Content: "private-file", Metadata: map[string]any{"key": "private-metadata"}}}
		events <- agent.AgentEvent{Type: agent.EventToolCallProposed, ToolCall: unknown}
		events <- agent.AgentEvent{Type: agent.EventToolCallRejected, ToolCall: unknown, Text: "private-denial"}
		events <- agent.AgentEvent{Type: agent.EventUsageUnconfirmed, Text: "private-error"}
		events <- agent.AgentEvent{Type: agent.EventTextDelta, Text: "done\nfixture-"}
		events <- agent.AgentEvent{Type: agent.EventTextDelta, Text: "credential\x1b[2K"}
		events <- agent.AgentEvent{Type: agent.EventUsageUpdate, Usage: provider.Usage{InputTokens: 17, OutputTokens: 8, CacheCreationInputTokens: 3}}
		events <- agent.AgentEvent{Type: agent.EventDone}
		close(events)
		var err error
		result.Output, result.Usage, err = collectRunProgress(ctx, events, opts.Progress)
		return result, err
	})
	code := runRunCommand([]string{"--jsonl", "private-prompt"}, &stdout, &stderr)
	require.Zero(t, code)
	for _, secret := range []string{"private-", "fixture-credential", "unknown-secret", "\x1b"} {
		require.NotContains(t, stdout.String()+stderr.String(), secret)
	}
	require.Contains(t, stderr.String(), agent.UnconfirmedUsage)
	rows := decodeRunProgress(t, stdout.String())
	var kinds []string
	for _, r := range rows {
		kinds = append(kinds, r.Type)
	}
	require.Equal(t, []string{"run.started", "session.started", "response.started", "usage", "tool.proposed", "tool.approved",
		"tool.completed", "tool.proposed", "tool.rejected", "usage.unconfirmed", "response.started", "usage", "result"}, kinds)
	require.Equal(t, "sid", rows[1].SessionID)
	require.Equal(t, 11, rows[3].Usage.InputTokens)
	require.NotNil(t, rows[3].Quote)
	require.Equal(t, 0.25, rows[3].Quote.USD)
	require.Equal(t, "standard", rows[3].Quote.Tier)
	require.Equal(t, "[REDACTED]", rows[3].Quote.Source)
	require.Equal(t, "read_file", rows[4].Tool)
	require.Equal(t, 1, rows[6].ToolIndex)
	require.True(t, *rows[6].OK)
	require.Equal(t, "other", rows[7].Tool)
	require.Equal(t, 2, rows[8].ToolIndex)
	require.Equal(t, 1, rows[9].Usage.UnconfirmedRequests)
	require.Equal(t, 17, rows[11].Usage.InputTokens)
	require.Equal(t, "done\n[REDACTED]", *rows[12].Output)
	require.Equal(t, runUsage{InputTokens: 28, OutputTokens: 13, CacheReadInputTokens: 7, CacheCreationInputTokens: 3, UnconfirmedRequests: 1}, *rows[12].Usage)
}

func TestRunJSONLTerminalFailures(t *testing.T) {
	for _, tc := range []struct {
		kind string
		err  error
		exit int
	}{
		{"run_failed", errors.New("private-failure"), 1},
		{"setup_failed", errors.New("private-configuration"), 1},
		{"approval_required", errRunApprovalUnavailable, 3},
		{"usage_unconfirmed", provider.ErrDeliveryUncertain, 1},
		{"timeout", context.DeadlineExceeded, 1},
		{"canceled", context.Canceled, 130},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			withRunExecutor(t, func(_ context.Context, opts runCommandOptions, _ io.Writer) (runResult, error) {
				result := runResult{Output: "private-partial", Usage: runUsage{InputTokens: 3}}
				if tc.kind != "setup_failed" {
					result.SessionID = "saved"
					require.NoError(t, opts.Progress.session(result))
				}
				return result, fmt.Errorf("private-body\x1b[2K: %w", tc.err)
			})
			var stdout, stderr bytes.Buffer
			code := runRunCommand([]string{"--jsonl", "private-input"}, &stdout, &stderr)
			require.Equal(t, tc.exit, code)
			require.NotContains(t, stdout.String()+stderr.String(), "private-")
			rows := decodeRunProgress(t, stdout.String())
			last := rows[len(rows)-1]
			require.Equal(t, tc.kind, last.ErrorKind)
			require.Equal(t, code, *last.ExitCode)
			require.Nil(t, last.Output)
			require.NotEmpty(t, last.Error)
			require.Equal(t, 3, last.Usage.InputTokens)
			if tc.kind == "setup_failed" {
				require.Len(t, rows, 2)
				require.NotContains(t, stderr.String(), "--resume")
			} else {
				require.Contains(t, stderr.String(), "saved")
			}
		})
	}
}

type runLineWriter func([]byte) (int, error)

func (f runLineWriter) Write(line []byte) (int, error) { return f(line) }

func TestRunJSONLBrokenOutputStopsWork(t *testing.T) {
	for failAt := 1; failAt <= 4; failAt++ {
		t.Run(fmt.Sprint(failAt), func(t *testing.T) {
			var writes int
			var invoked bool
			withRunExecutor(t, func(ctx context.Context, opts runCommandOptions, _ io.Writer) (runResult, error) {
				invoked = true
				result := runResult{SessionID: "saved"}
				if err := opts.Progress.session(result); err != nil {
					require.ErrorIs(t, ctx.Err(), context.Canceled)
					return result, err
				}
				opts.Progress.observe(agent.AgentEvent{Type: agent.EventTextDelta, Text: "answer"})
				if failAt == 3 {
					require.ErrorIs(t, ctx.Err(), context.Canceled)
					opts.Progress.observe(agent.AgentEvent{Type: agent.EventUsageUnconfirmed})
				}
				return result, ctx.Err()
			})
			stdout := runLineWriter(func(line []byte) (int, error) {
				writes++
				if writes == failAt {
					if failAt == 3 {
						return len(line) - 1, nil
					}
					return 0, errors.New("private-pipe-error")
				}
				return len(line), nil
			})
			var stderr bytes.Buffer
			require.Equal(t, 1, runRunCommand([]string{"--jsonl", "test"}, stdout, &stderr))
			require.Equal(t, failAt, writes)
			require.Equal(t, failAt != 1, invoked)
			require.Contains(t, stderr.String(), "write JSON Lines")
			require.NotContains(t, stderr.String(), "private-pipe-error")
		})
	}
}

func TestRunJSONLUsageErrors(t *testing.T) {
	withRunExecutor(t, func(context.Context, runCommandOptions, io.Writer) (runResult, error) {
		t.Fatal("invalid arguments started the agent")
		return runResult{}, nil
	})
	for _, args := range [][]string{
		{"--jsonl"}, {"--jsonl", "--json", "task"}, {"--json", "--jsonl", "task"},
		{"--jsonl", "--provider"}, {"--jsonl", "--private-bad-flag"}, {"--jsonl", "--permission-mode", "private-mode", "task"},
		{"--jsonl=private-flag-value", "task"}, {"--private-bad-flag", "--jsonl", "task"},
	} {
		var stdout, stderr bytes.Buffer
		require.Equal(t, 2, runRunCommand(args, &stdout, &stderr))
		require.Empty(t, stdout.String())
		require.NotEmpty(t, stderr.String())
		require.NotContains(t, stderr.String(), "private-")
	}
	var stdout, stderr bytes.Buffer
	require.Zero(t, runRunCommand([]string{"--jsonl", "--help"}, &stdout, &stderr))
	require.Contains(t, stdout.String(), "--jsonl")
	require.Empty(t, stderr.String())
}

func configureJSONLFixture(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	home := t.TempDir()
	t.Setenv(config.HomeEnv, home)
	t.Chdir(t.TempDir())
	cfg := config.Default()
	cfg.Default.Provider, cfg.Default.Model = "stream-test", "fictional"
	cfg.Behavior.ProviderMaxRetries = 1
	cfg.Providers["stream-test"] = config.ProviderConfig{
		Type: "openai_compatible", BaseURL: server.URL + "/v1", APIKey: "fixture-secret",
		DefaultModel: "fictional", Models: []config.ProviderModelConfig{{ID: "fictional", InputPer1M: 1, OutputPer1M: 3}},
	}
	require.NoError(t, cfg.SaveTo(filepath.Join(home, "config.toml")))
}

// The provider refuses to finish until the CLI's first response event really
// reaches stdout. Buffering events until the end of the run fails this test.
func TestRunJSONLStreamsBeforeProviderFinishes(t *testing.T) {
	seen := make(chan struct{}, 1)
	configureJSONLFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello fixture-\"}}]}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-seen:
		case <-r.Context().Done():
			return
		case <-time.After(5 * time.Second):
			t.Error("no live response.started event")
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"secret\"},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":17,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")
	})
	var stdout, stderr bytes.Buffer
	sink := runLineWriter(func(data []byte) (int, error) {
		var row runProgressEvent
		require.NoError(t, json.Unmarshal(data, &row))
		if row.Type == "response.started" {
			seen <- struct{}{}
		}
		return stdout.Write(data)
	})
	require.Zero(t, runRunCommand([]string{"--jsonl", "private-prompt"}, sink, &stderr), stderr.String())
	rows := decodeRunProgress(t, stdout.String())
	require.Len(t, rows, 5)
	require.Equal(t, "stream-test", rows[1].Provider)
	require.Equal(t, "response.started", rows[2].Type)
	require.Equal(t, "usage", rows[3].Type)
	require.Equal(t, 17, rows[3].Usage.InputTokens)
	require.NotNil(t, rows[3].Quote)
	require.True(t, rows[3].Quote.Known)
	require.InDelta(t, 23.0/1e6, rows[3].Quote.USD, 1e-10)
	require.Equal(t, "hello [REDACTED]", *rows[4].Output)
	require.NotContains(t, stdout.String()+stderr.String(), "private-prompt")
	require.NotContains(t, stdout.String()+stderr.String(), "fixture-secret")
}

func TestRunJSONLCancelsActiveRequest(t *testing.T) {
	closed := make(chan struct{})
	configureJSONLFixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"private-partial\"}}]}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(closed)
		case <-time.After(5 * time.Second):
			t.Error("provider did not observe cancellation")
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	sink := runLineWriter(func(data []byte) (int, error) {
		if bytes.Contains(data, []byte(`"type":"response.started"`)) {
			cancel()
		}
		return stdout.Write(data)
	})
	require.Equal(t, runExitCanceled, runJSONLines(ctx, runCommandOptions{Prompt: "test"}, sink, &stderr))
	rows := decodeRunProgress(t, stdout.String())
	last := rows[len(rows)-1]
	require.Equal(t, "canceled", last.ErrorKind)
	require.Equal(t, runExitCanceled, *last.ExitCode)
	require.Nil(t, last.Output)
	require.NotContains(t, stdout.String()+stderr.String(), "private-partial")
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("provider connection remained open")
	}
}
