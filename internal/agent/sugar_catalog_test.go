package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/sugar"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/tools"
)

func TestSugarActiveTurnLoadsCatalogBeforeChoosingTools(t *testing.T) {
	t.Setenv("SUGAR_TASK_API_ROOT", "")
	const id = "sugar/example/chat"
	for _, tc := range []struct {
		name, catalog string
		window        int
		tools         bool
	}{
		{"reported", `{"data":[{"id":"sugar/example/chat","capabilities":{"tools":false},"context_window":32768}]}`, 32768, false},
		{"legacy", `{"data":[{"id":"sugar/example/chat"}]}`, 128000, true},
		{"unavailable", "", 128000, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lookups, turns atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "Bearer fixture-key", r.Header.Get("Authorization"))
				switch r.URL.Path {
				case "/api/v1/models":
					lookups.Add(1)
					if tc.catalog == "" {
						w.WriteHeader(503)
						return
					}
					fmt.Fprint(w, tc.catalog)
				case "/api/v1/chat/completions":
					turns.Add(1)
					var body map[string]any
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					assert.Equal(t, id, body["model"])
					_, found := body["tools"]
					assert.Equal(t, tc.tools, found)
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}

data: [DONE]

`)
				default:
					t.Error("unexpected request")
					w.WriteHeader(400)
				}
			}))
			defer srv.Close()
			reg := provider.NewRegistry()
			p := sugar.NewWithBaseURL(srv.URL, "fixture-key")
			reg.Register(p)
			require.NoError(t, reg.SetActive("sugar", id))
			tr := tools.NewRegistry()
			tr.Register(&recordingTool{name: "lookup"})
			sm := session.NewManager(t.TempDir())
			_, err := sm.New("sugar", id)
			require.NoError(t, err)
			a := New(Config{Registry: reg, Tools: tr, Session: sm, Approver: AutoApprove()})
			require.Equal(t, 128000, p.ContextWindow(id))
			require.Zero(t, lookups.Load())
			for i := 0; i < 2; i++ {
				for event := range a.Run(t.Context(), "test") {
					require.NotEqual(t, EventError, event.Type, "%v", event.Error)
				}
			}
			require.Equal(t, int32(1), lookups.Load())
			require.Equal(t, int32(2), turns.Load())
			require.Equal(t, tc.window, p.ContextWindow(id))
		})
	}
}
