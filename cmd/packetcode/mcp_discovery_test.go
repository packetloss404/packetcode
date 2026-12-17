package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/mcp"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
)

// Exercise the real stdio handshake and alias registration. Only the child
// launched by TestLMStudioResumedMCPSelection reads protocol data on stdin.
func TestMCPSchemaFixture(t *testing.T) {
	if os.Getenv("PACKETCODE_SCHEMA_FIXTURE") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var in struct {
			ID     json.RawMessage       `json:"id"`
			Method string                `json:"method"`
			Params struct{ Name string } `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &in) != nil {
			t.Fatal("invalid RPC request")
		}
		var result string
		switch in.Method {
		case "initialize":
			result = fmt.Sprintf(`{"protocolVersion":%q,"capabilities":{"tools":{}},"serverInfo":{"name":"fixture","version":"1"}}`, mcp.ProtocolVersion)
		case "notifications/initialized":
			continue
		case "tools/list":
			result = fmt.Sprintf(`{"tools":[
				{"name":"big","description":%q,"inputSchema":{"type":"object"}},
				{"name":"omit","description":"hidden","inputSchema":{"type":"object"}},
				{"name":"small","description":"hello","inputSchema":{"type":"object"}}
			]}`, strings.Repeat("x", 900))
		case "tools/call":
			if in.Params.Name != "small" {
				t.Fatal("unexpected MCP tool")
			}
			result = `{"content":[{"type":"text","text":"fixture-answer"}]}`
		default:
			t.Fatal("unexpected RPC method")
		}
		if err := json.NewEncoder(os.Stdout).Encode(map[string]any{
			"jsonrpc": "2.0", "id": in.ID, "result": json.RawMessage(result),
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLMStudioResumedMCPSelection(t *testing.T) {
	defer isolateDoctorEnv(t)()
	cfg, opts := testRuntimeConfig(t)
	cfg.Discovery.LMStudio = true
	exe, err := os.Executable()
	require.NoError(t, err)
	opts.MCPServers = []mcp.ServerConfig{{
		Name: "fixture", Command: exe, Args: []string{"-test.run=^TestMCPSchemaFixture$"},
		Env:     map[string]string{"PACKETCODE_SCHEMA_FIXTURE": "1", "GORACE": "atexit_sleep_ms=0"},
		Enabled: true, TimeoutSec: 5,
	}}
	opts.FailOnMCPError = true
	opts.EnableCostTracker = true
	opts.CostTallyPath = filepath.Join(t.TempDir(), "cost.json")
	sm := session.NewManager(opts.SessionsDir)
	s, err := sm.NewForWorkspace("lmstudio", "coder", session.Workspace{WorkingDir: opts.Root})
	require.NoError(t, err)
	require.NoError(t, sm.SetMCPPolicy(session.MCPPolicy{
		Only: true, Names: []string{"fixture__big", "fixture__small"}, Budget: 60,
	}))
	opts.ResumeID = s.ID

	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/api/v1/models" {
			fmt.Fprint(w, loadedLLMs)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected provider request")
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		var body struct {
			Model    string
			Tools    []struct{ Function struct{ Name string } }
			Messages []struct{ Role, Content string }
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "coder" {
			t.Error("invalid model request")
		}
		var names []string
		for _, tool := range body.Tools {
			names = append(names, tool.Function.Name)
		}
		checkMCPNames(t, names)
		w.Header().Set("Content-Type", "text/event-stream")
		switch posts.Add(1) {
		case 1:
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"fixture-call","function":{"name":"fixture__small","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
		case 2:
			last := body.Messages[len(body.Messages)-1]
			if last.Role != "tool" || !strings.Contains(last.Content, "fixture-answer") {
				t.Error("expected the selected MCP tool's response")
			}
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n")
		default:
			t.Error("unexpected additional provider request")
		}
		fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":3}}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	opts.LMStudioProbe = localProbe(srv.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	rt, err := buildPacketRuntime(ctx, opts)
	require.NoError(t, err)
	defer rt.Close()
	require.True(t, rt.Resumed)
	require.Equal(t, "lmstudio", rt.Provider)
	require.Len(t, rt.Tools.MCPReport(rt.Sessions.MCPPolicy()), 3)
	a := rt.NewAgent(agent.AutoApprove())
	p, model := rt.Registry.Active()
	preview, ok := a.PreflightRequest(p, model, "check")
	require.True(t, ok)
	var names []string
	for _, tool := range preview.Tools {
		names = append(names, tool.Name)
	}
	checkMCPNames(t, names)
	output, usage, err := collectRunEvents(ctx, a.Run(ctx, "check"))
	require.NoError(t, err)
	require.Equal(t, "ok", output)
	require.EqualValues(t, 2, posts.Load())
	require.Equal(t, 40, usage.InputTokens)
	receipts := rt.CostTracker.Receipts(2)
	require.Len(t, receipts, 2)
	for _, row := range receipts {
		require.Equal(t, provider.Quote{Source: "local", Known: true}, row.Quote)
	}
}

func checkMCPNames(t *testing.T, names []string) {
	t.Helper()
	found := map[string]bool{}
	for _, name := range names {
		found[name] = true
	}
	if !found["read_file"] || !found["fixture__small"] || found["fixture__big"] || found["fixture__omit"] {
		t.Errorf("unexpected tool offer %v", names)
	}
}
