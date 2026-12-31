package subq

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

type probeReceipt struct {
	first    time.Duration
	usage    provider.Usage
	estimate provider.Quote
}

// Send only synthetic history, including one prerecorded tool exchange.
// The probe never executes a tool or prints provider strings.
func probePair(ctx context.Context, p *Provider, lines int) ([]probeReceipt, error) {
	req := provider.ChatRequest{Model: DefaultModel, Stream: true, SessionID: "packetcode-verification", ReasoningEffort: "low", MaxTokens: 16384,
		Tools: []provider.ToolDefinition{{Name: "lookup", Description: "Retrieve a sample.", Parameters: []byte(`{"type":"object","properties":{}}`)}},
		Messages: []provider.Message{
			{Role: provider.RoleUser, Content: strings.Repeat("Synthetic sample record for testing.\n", lines) + "Read the sample."},
			{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "pc_test", Name: "lookup", Arguments: "{}"}}},
			{Role: provider.RoleTool, ToolCallID: "pc_test", Name: "lookup", Content: "sample-42"},
			{Role: provider.RoleUser, Content: "Return only the value in the tool result. Do not call tools."},
		}}
	var receipts []probeReceipt
	for range 2 {
		start := time.Now()
		stream, err := p.ChatCompletion(ctx, req)
		if err != nil {
			return receipts, fmt.Errorf("generation could not start")
		}
		var receipt probeReceipt
		var answer strings.Builder
		for event := range stream {
			if event.Error != nil {
				return receipts, fmt.Errorf("provider stream failed")
			}
			switch event.Type {
			case provider.EventTextDelta, provider.EventReasoningDelta:
				if receipt.first == 0 {
					receipt.first = time.Since(start)
				}
				if event.Type == provider.EventTextDelta && answer.Len() < 1024 {
					answer.WriteString(event.TextDelta)
				}
			case provider.EventDone:
				if event.Usage == nil || !event.Usage.Valid() {
					return receipts, fmt.Errorf("no valid terminal usage")
				}
				receipt.usage = *event.Usage
				receipt.estimate = provider.QuoteUsage(p, req.Model, receipt.usage)
			}
		}
		if receipt.usage.InputTokens == 0 || receipt.first == 0 || !strings.Contains(answer.String(), "sample-42") {
			return receipts, fmt.Errorf("incomplete usage or tool replay")
		}
		receipts = append(receipts, receipt)
	}
	return receipts, nil
}

func TestSyntheticSubQProbe(t *testing.T) {
	p := mock(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"sample-42"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1200,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":512}}}

data: [DONE]

`)
	})
	results, err := probePair(t.Context(), p, 10)
	require.NoError(t, err)
	require.Len(t, results, 2)
	require.Equal(t, 512, results[1].usage.CacheReadInputTokens)
	require.True(t, results[0].estimate.Known)
}

func TestLiveSubQPaidUsage(t *testing.T) {
	if os.Getenv("SUBQ_VERIFY_PAID") != "1" {
		t.Skip("requires separate authorization for two paid Savant requests")
	}
	key := os.Getenv("PACKETCODE_SUBQ_API_KEY")
	if key == "" {
		t.Fatal("missing explicit test account")
	}
	lines, err := strconv.Atoi(os.Getenv("SUBQ_PROBE_LINES"))
	if err != nil || lines < 1 || lines > 320000 {
		t.Fatal("choose SUBQ_PROBE_LINES in 1..320000")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	results, err := probePair(ctx, New(key), lines)
	for i, r := range results {
		t.Logf("request=%d first_delta=%s input=%d cached=%d output=%d estimated_usd=%.8f", i+1, r.first, r.usage.InputTokens, r.usage.CacheReadInputTokens, r.usage.OutputTokens, r.estimate.USD)
	}
	require.NoError(t, err)
	require.Positive(t, results[1].usage.CacheReadInputTokens, "cache reuse not confirmed")
}
