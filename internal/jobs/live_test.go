package jobs

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/redact"
)

func TestLiveTranscriptProtectsEveryPrefix(t *testing.T) {
	const secret = "fixture/credential"
	filter := redact.New(secret)
	for _, value := range []string{
		secret, "fixture%2fcredential", "fixture\\u002fcredential",
		"fix\x1b[31mture/credential", base64.StdEncoding.EncodeToString([]byte(secret)),
	} {
		for end := 1; end <= len(value); end++ {
			text := liveText(filter, "Hello "+value[:end], false)
			require.Contains(t, []string{"Hello ", "Hello [REDACTED]"}, text, "value %q at %d", value, end)
		}
	}
	for _, value := range []string{
		"password=private", "Authorization: Bearer private", "Cookie: user=private",
		"https://private@example.test/path", "https://example.test/?access_token=private",
	} {
		for end := 1; end <= len(value); end++ {
			require.NotContains(t, liveText(filter, value[:end], false), "pri")
		}
		require.NotContains(t, liveText(filter, value, true), "private")
	}
	require.Equal(t, "safe", liveText(filter, "safe\x1b]52;c;clipboard", false))
	require.Equal(t, "safe text", liveText(filter, "safe\x1b]52;c;clipboard\a text", false))
	// Only a clean end can flush harmless text resembling a key prefix.
	require.Equal(t, "A fix", liveText(filter, "A fix", true))
	require.Equal(t, "A ", liveText(filter, "A fix", false))
}

func TestLiveTranscriptIsBoundedAndDetached(t *testing.T) {
	const secret = "synthetic-token"
	j := &Job{ID: "one", State: StateRunning}
	m := &Manager{jobs: map[string]*Job{j.ID: j}, cfg: Config{OutputFilter: redact.New(secret)}}
	_, _, ok := m.LiveTranscript("missing")
	require.False(t, ok)
	for range maxLiveMessages + 8 {
		m.liveTool(j, "read_file")
	}
	_, msgs, ok := m.LiveTranscript(j.ID)
	require.True(t, ok)
	require.Len(t, msgs, maxLiveMessages+1)
	require.Contains(t, msgs[0].Content, "omitted")
	msgs[1].Name = "changed"
	_, msgs, _ = m.LiveTranscript(j.ID)
	require.Equal(t, "read_file", msgs[1].Name)

	j.live.setReply(strings.Repeat("🧪", (maxLiveBytes-12)/4) + secret + strings.Repeat("x", maxLiveBytes*10))
	require.LessOrEqual(t, len(j.live.current), maxLiveBytes+1)
	_, msgs, _ = m.LiveTranscript(j.ID)
	last := msgs[len(msgs)-1]
	require.LessOrEqual(t, len(last.Content), maxLiveBytes)
	require.True(t, utf8.ValidString(last.Content))
	require.Contains(t, last.Content, "[reply clipped]")
	require.NotContains(t, last.Content, "synth")
	m.finishLiveReply(j, true)
	require.Empty(t, j.live.current)
	require.LessOrEqual(t, j.live.bytes, maxLiveBytes)
	m.liveTool(j, "read_file")
	j.live.setReply("new reply")
	_, msgs, _ = m.LiveTranscript(j.ID)
	require.Equal(t, "new reply", msgs[len(msgs)-1].Content)
}

func TestLiveTranscriptOmitsToolPayloadsReasoningAndHistory(t *testing.T) {
	const secret = "synthetic-token"
	p := &scriptedProvider{turns: [][]provider.StreamEvent{{
		{Type: provider.EventReasoningDelta, TextDelta: "private reasoning", Summary: true},
		{Type: provider.EventTextDelta, TextDelta: "Working synthetic-"},
		{Type: provider.EventTextDelta, TextDelta: "token"},
		{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: 0, ID: "private id", Name: "missing_tool"}},
		{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{Index: 0, ArgumentsDelta: "{\"data\":\"private input\"}"}},
		{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: 0}},
		{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 2}},
	}, {
		{Type: provider.EventTextDelta, TextDelta: "Done password=private"},
		{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 2, OutputTokens: 1}},
	}}}
	m, _ := newTestManager(t, p, func(c *Config) { c.OutputFilter = redact.New(secret) })
	job, err := m.Spawn(SpawnRequest{Prompt: "private prompt"})
	require.Nil(t, err)
	waitTerminal(t, m, job.ID, StateCompleted)
	header, msgs, ok := m.LiveTranscript(job.ID)
	require.True(t, ok)
	require.Empty(t, header.Prompt)
	require.Empty(t, header.Artifacts)
	require.Empty(t, header.LastMessage)
	require.Equal(t, []provider.Message{
		{Role: provider.RoleAssistant, Content: "Working [REDACTED]"},
		{Role: provider.RoleTool, Name: "missing_tool"},
		{Role: provider.RoleAssistant, Content: "Done password=[REDACTED]"},
	}, msgs)
	snap, _ := m.Get(job.ID)
	require.Equal(t, ResultStatusPending, snap.ResultStatus)
}

func TestLiveTranscriptInterruptedReplyDropsPendingSecret(t *testing.T) {
	p := &scriptedProvider{turns: [][]provider.StreamEvent{{
		{Type: provider.EventTextDelta, TextDelta: "visible synthetic-"},
		{Type: provider.EventError, Error: errors.New("private error")},
	}}}
	m, _ := newTestManager(t, p, func(c *Config) { c.OutputFilter = redact.New("synthetic-token") })
	job, err := m.Spawn(SpawnRequest{Prompt: "test"})
	require.Nil(t, err)
	_, ok := m.WaitForJob(job.ID, 15*time.Second)
	require.True(t, ok)
	header, msgs, ok := m.LiveTranscript(job.ID)
	require.True(t, ok)
	require.Equal(t, StateFailed, header.State)
	require.Empty(t, header.Error)
	require.Equal(t, []provider.Message{{Role: provider.RoleAssistant, Content: "visible "}}, msgs)
}
