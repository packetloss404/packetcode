package responses

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestRefusalIsTerminalWithReceipt(t *testing.T) {
	const receipt = `"usage":{"input_tokens":80,"output_tokens":8,"input_tokens_details":{"cached_tokens":60}}`
	const part = `{"type":"refusal","refusal":"Cannot help."}`
	const item = `{"type":"message","role":"assistant","content":[` + part + `]}`
	const deltas = `data: {"type":"response.refusal.delta","delta":"Cannot "}
data: {"type":"response.refusal.delta","delta":"help."}
`
	const done = `data: {"type":"response.refusal.done","refusal":"Cannot help."}
`
	const completed = `data: {"type":"response.completed","response":{` + receipt + `}}`
	const terminalOnly = `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"reasoning"},` + item + `],` + receipt + `}}`
	for name, body := range map[string]string{
		"split deltas": deltas + completed,
		"refusal done": done + completed,
		"part":         `data: {"type":"response.content_part.done","part":` + part + `}` + "\n" + completed,
		"output item":  `data: {"type":"response.output_item.done","item":` + item + `}` + "\n" + completed,
		"terminal":     terminalOnly,
		"repeated":     deltas + done + terminalOnly,
	} {
		t.Run(name, func(t *testing.T) {
			for _, backend := range []Backend{BackendOpenAIAPI, BackendChatGPT} {
				events := collectBackend(t, body+"\n\n", backend)
				require.Len(t, events, 1)
				require.Equal(t, provider.EventError, events[0].Type)
				require.ErrorIs(t, events[0].Error, ErrRefusal)
				require.EqualError(t, events[0].Error, backend.name()+" declined the request (refusal): Cannot help.")
				require.Equal(t, &provider.Usage{InputTokens: 80, OutputTokens: 8, CacheReadInputTokens: 60}, events[0].Usage)
			}
		})
	}
}

func TestRefusalWithoutDetailOrUsage(t *testing.T) {
	events := collectBackend(t, `data: {"type":"response.content_part.added","part":{"type":"refusal","refusal":""}}
data: {"type":"response.completed"}
`, BackendChatGPT)
	require.Len(t, events, 1)
	require.ErrorIs(t, events[0].Error, ErrRefusal)
	require.Nil(t, events[0].Usage)
}

func TestRefusalSuppressesFurtherToolsAndPreservesFailure(t *testing.T) {
	const declined = `data: {"type":"response.refusal.delta","delta":"incomplete sensitive detail"}
data: {"type":"response.output_item.done","item":{"type":"function_call","call_id":"c1","name":"lookup","arguments":"{}"}}
`
	events := collectBackend(t, declined, BackendChatGPT)
	require.Len(t, events, 1)
	require.ErrorIs(t, events[0].Error, ErrRefusal)
	require.ErrorContains(t, events[0].Error, "missing response.completed")
	require.NotContains(t, events[0].Error.Error(), "sensitive detail")
	events = collectBackend(t, declined+`data: {"type":"response.completed","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":10,"output_tokens":5}}}`, BackendChatGPT)
	require.Len(t, events, 1)
	require.ErrorContains(t, events[0].Error, "max_output_tokens")
	require.Equal(t, &provider.Usage{InputTokens: 10, OutputTokens: 5}, events[0].Usage)
}

func TestRefusalSanitizesCompleteDetail(t *testing.T) {
	for name, suffix := range map[string]string{"split": "credential", "oversize": strings.Repeat("x", int(provider.MaxErrorBodyBytes))} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, `data: {"type":"response.refusal.delta","delta":"Blocked synthetic-"}
data: {"type":"response.refusal.delta","delta":"`+suffix+`"}
data: {"type":"response.completed"}
`)
			}))
			defer srv.Close()
			client := NewAPIKeyClient(srv.URL, "synthetic-credential")
			ch, err := client.ChatCompletion(t.Context(), provider.ChatRequest{Model: "fixture"})
			require.NoError(t, err)
			events := collect(ch)
			require.Len(t, events, 1)
			require.ErrorIs(t, events[0].Error, ErrRefusal)
			require.NotContains(t, events[0].Error.Error(), "synthetic-")
			if name == "split" {
				require.ErrorContains(t, events[0].Error, "Blocked [redacted]")
			}
		})
	}
}
