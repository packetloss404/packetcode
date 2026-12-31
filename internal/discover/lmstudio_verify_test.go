package discover

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func checkLookupPair(t *testing.T, events []provider.StreamEvent) {
	t.Helper()
	var calls [2]provider.ToolCall
	var starts, ends, done int
	for _, event := range events {
		if event.Type == provider.EventError || event.Error != nil {
			t.Fatal("provider stream failed")
		}
		if event.Type == provider.EventDone {
			done++
			continue
		}
		if event.ToolCall == nil {
			continue
		}
		d := event.ToolCall
		require.True(t, d.Index == 0 || d.Index == 1)
		c := &calls[d.Index]
		switch event.Type {
		case provider.EventToolCallStart:
			starts++
			c.ID = d.ID
			c.Name = d.Name
		case provider.EventToolCallEnd:
			ends++
		}
		c.Arguments += d.ArgumentsDelta
	}
	require.Equal(t, 2, starts)
	require.Equal(t, 2, ends)
	require.Equal(t, 1, done)
	require.True(t, calls[0].ID != calls[1].ID)
	var found [2]bool
	for _, c := range calls {
		require.True(t, c.ID != "" && c.Name == "lookup")
		var args struct {
			N int `json:"n"`
		}
		require.True(t, json.Unmarshal([]byte(c.Arguments), &args) == nil && (args.N == 1 || args.N == 2))
		found[args.N-1] = true
	}
	require.Equal(t, [2]bool{true, true}, found)
}

func TestLiveLMStudioInstances(t *testing.T) {
	if os.Getenv("LMSTUDIO_VERIFY") != "1" {
		t.Skip("requires two selected loaded LM Studio instances")
	}
	tool, text := os.Getenv("LMSTUDIO_TOOL_MODEL"), os.Getenv("LMSTUDIO_TEXT_MODEL")
	require.True(t, tool != "" && text != "" && tool != text, "choose one tool-trained and one plain text instance")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	p, err := LMStudio(ctx)
	require.NoError(t, err)
	require.True(t, p.SupportsTools(tool))
	require.True(t, p.lookup(text).ID != "" && !p.SupportsTools(text))
	req := provider.ChatRequest{Model: text, Stream: true, MaxTokens: 1024, Messages: []provider.Message{{Role: provider.RoleUser, Content: "Reply with the word hello."}}}
	run := func() []provider.StreamEvent {
		events, err := p.ChatCompletion(ctx, req)
		if err != nil {
			t.Fatal("local generation could not start")
		}
		var got []provider.StreamEvent
		for e := range events {
			if e.Error != nil || len(got) >= 4096 {
				t.Fatal("invalid or oversized local response")
			}
			got = append(got, e)
		}
		require.NoError(t, ctx.Err())
		return got
	}
	var answer, done bool
	for _, e := range run() {
		require.Nil(t, e.ToolCall)
		if strings.TrimSpace(e.TextDelta) != "" {
			answer = true
		}
		if e.Type == provider.EventDone {
			done = true
		}
	}
	require.True(t, answer && done)
	req.Tools = []provider.ToolDefinition{{Name: "lookup", Description: "Look up a number", Parameters: []byte(`{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}`)}}
	_, err = p.ChatCompletion(ctx, req)
	require.ErrorContains(t, err, "does not report tool support")
	req.Model = tool
	req.Messages[0].Content = "Make two parallel lookup calls in one response, one for n=1 and another for n=2."
	checkLookupPair(t, run())
}
