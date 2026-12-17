package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/mcp"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
)

const remoteSettings = `[mcp.demo.http]
url = "%s/hidden-path"
allowed_origins = ["%s"]
allowed_address_classes = ["loopback"]
allow_plain_http = true
redirects = "deny"
max_redirect_hops = 0
proxy = "disabled"
tls = "none"
compression = "identity"
credential = "bearer-env"
credential_env = "PC_HTTP_FIXTURE"
approval = "call"
timeout_sec = 5
reconnect = "manual"
max_reconnect_attempts = 0
max_response_bytes = 262144
max_event_bytes = 16384
max_header_bytes = 8192
max_output_bytes = 131072
`

func TestRemoteMCPDoctorAndInvalidContractIsolation(t *testing.T) {
	defer isolateDoctorEnv(t)()
	secret := "synthetic-credential-for-test"
	t.Setenv("PC_HTTP_FIXTURE", secret)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	defer srv.Close()
	original := fmt.Sprintf(remoteSettings, srv.URL, srv.URL)
	path, err := config.ConfigPath()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	load := func(text string) *config.Config {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(text), 0600))
		cfg, err := config.Load()
		require.NoError(t, err)
		return cfg
	}
	cfg := load(original)
	require.Empty(t, cfg.CompatProblems())
	require.Empty(t, cfg.ValidationProblems())
	require.NotContains(t, cfg.OutputFilter().Text(secret), secret)
	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--check", "mcp", "--json"}, &stdout, &stderr)
	require.Zero(t, code, stdout.String()+stderr.String())
	require.Contains(t, stdout.String(), srv.URL)
	require.NotContains(t, stdout.String()+stderr.String(), secret)
	require.NotContains(t, stdout.String(), "hidden-path")
	require.NoError(t, cfg.SetActiveModel("ollama", "test"))
	cfg, err = config.Load()
	require.NoError(t, err)
	sc := mcpServerConfigsFrom(cfg)[0]
	_, err = mcp.BindRemoteConfig(sc)
	require.NoError(t, err)
	t.Setenv("PC_HTTP_FIXTURE", "")
	var report doctorReport
	doctorBuilder().AddMCPChecks(&report, cfg, t.TempDir())
	assertDoctorCheck(t, report, "mcp.demo", doctorFail)
	t.Setenv("PC_HTTP_FIXTURE", secret)

	for _, bad := range []string{
		strings.Replace(original, "allow_plain_http = true", "", 1),
		strings.Replace(original, "max_redirect_hops = 0", "", 1),
		strings.Replace(original, "max_reconnect_attempts = 0", "", 1),
		strings.Replace(original, "timeout_sec = 5", "timeout_sec = 0", 1),
		strings.Replace(original, "timeout_sec = 5", `timeout_sec = "bad"`, 1),
		strings.Replace(original, "credential_env", "Credential_Env", 1),
		"[mcp.demo]\napi_key = \"forbidden\"\n" + original,
		"[mcp.demo]\nhttp = \"not-a-table\"\ncommand = \"unused\"\n",
		strings.Replace(original, "hidden-path", "hidden-path?token="+secret, 1),
		original + "credential_value = " + fmt.Sprintf("%q", secret),
		"[mcp.demo]\ncommand = \"unused\"\n" + original,
		"[mcp.demo]\ntransport = \"unknown\"\ncommand = \"unused\"\n",
	} {
		cfg := load(bad + "\n[mcp.other]\ncommand = \"other\"\n")
		servers := mcpServerConfigsFrom(cfg)
		require.Len(t, servers, 2)
		require.Nil(t, servers[1].RemoteHTTP)
		require.Equal(t, "other", servers[1].Command)
		require.NotNil(t, servers[0].RemoteHTTP)
		require.Empty(t, servers[0].Command)
		_, err := mcp.NewClient(t.Context(), servers[0], t.TempDir(), mcp.ClientInfo{})
		require.Error(t, err)
		report = doctorReport{}
		doctorBuilder().AddMCPChecks(&report, cfg, t.TempDir())
		assertDoctorCheck(t, report, "mcp.demo", doctorFail)
		require.NotContains(t, fmt.Sprint(report, err), secret)
	}
	for _, name := range []string{secret, "invalid:" + secret} {
		cfg := load(strings.Replace(original, "mcp.demo.", "mcp."+fmt.Sprintf("%q", name)+".", 1))
		report = doctorReport{}
		doctorBuilder().AddMCPChecks(&report, cfg, t.TempDir())
		status, err := (&packetMCPLister{cfg: cfg}).ListMCPServers()
		require.NoError(t, err)
		require.NotContains(t, fmt.Sprint(report, status, cfg.ValidationProblems(), cfg.CompatProblems()), secret)
	}
	require.Zero(t, requests.Load())
}

func TestRemoteMCPRuntimeApprovalAndProvenance(t *testing.T) {
	defer isolateDoctorEnv(t)()
	secret := "synthetic-remote-credential"
	t.Setenv("PC_HTTP_FIXTURE", secret)
	t.Setenv("PACKETCODE_MODEL_TOOL_RESULT_LIMIT_BYTES", "16384")
	var dispatched, posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			if r.Header.Get("Authorization") != "" {
				t.Error("credential crossed transport boundary")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			if posts.Add(1)%2 == 1 {
				fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"remote-call","function":{"name":"demo__lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
			} else {
				fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`+"\n\n")
			}
			fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5}}`+"\n\ndata: [DONE]\n\n")
			return
		}
		if r.URL.Path != "/hidden-path" || r.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("unexpected MCP request")
		}
		var req struct {
			ID     int
			Method string
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("invalid JSON-RPC request")
		}
		w.Header().Set("Content-Type", "application/json")
		var reply string
		switch req.Method {
		case "initialize":
			reply = fmt.Sprintf(`{"protocolVersion":%q,"capabilities":{"tools":{}},"serverInfo":{"name":"fixture","version":"1"}}`, mcp.ProtocolVersion)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/list":
			reply = `{"tools":[{"name":"lookup","description":"untrusted description","inputSchema":{"type":"object","properties":{}}}]}`
		case "tools/call":
			dispatched.Add(1)
			reply = fmt.Sprintf(`{"content":[{"type":"text","text":%q}]}`, secret+" "+strings.Repeat("x", 85000))
		default:
			t.Errorf("unexpected request method %s", req.Method)
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, req.ID, reply)
	}))
	defer srv.Close()
	_, opts := testRuntimeConfig(t)
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(fmt.Sprintf(remoteSettings, srv.URL, srv.URL)), 0600))
	cfg, err := config.LoadFrom(path)
	require.NoError(t, err)
	cfg.Default = config.DefaultConfig{Provider: "fixture", Model: "model"}
	optional := false
	cfg.Providers["fixture"] = config.ProviderConfig{Type: "openai_compatible", BaseURL: srv.URL + "/v1", APIKeyRequired: &optional}
	opts.Config, opts.MCPServersSet, opts.FailOnMCPError = cfg, false, true
	opts.PermissionPolicy = permissions.DefaultPolicy().WithProfile(permissions.ProfileFull)
	rt, err := buildPacketRuntime(t.Context(), opts)
	require.NoError(t, err)
	defer rt.Close()
	require.Equal(t, srv.URL, rt.MCPReports[0].RemoteOrigin)
	tool, ok := rt.Tools.Get("demo__lookup")
	require.True(t, ok)
	require.NotContains(t, tool.Description(), "untrusted description")
	block := &nonInteractiveApprover{}
	_, _, err = collectRunEvents(t.Context(), rt.NewAgent(block).Run(t.Context(), "first"))
	require.NoError(t, err)
	require.True(t, block.Asked())
	require.Zero(t, dispatched.Load())
	_, _, err = collectRunEvents(t.Context(), rt.NewAgent(agent.AutoApprove()).Run(t.Context(), "second"))
	require.NoError(t, err)
	require.EqualValues(t, 1, dispatched.Load())
	messages := rt.CurrentSession().Messages
	for _, list := range [][]provider.Message{messages, session.ModelMessages(messages)} {
		msg := list[len(list)-2]
		require.Equal(t, provider.RoleTool, msg.Role)
		require.Equal(t, "remote-call", msg.ToolCallID)
		require.Contains(t, msg.Content, "[BEGIN UNTRUSTED REMOTE MCP OUTPUT")
		require.Contains(t, msg.Content, srv.URL)
		require.True(t, strings.HasSuffix(msg.Content, "[END UNTRUSTED REMOTE MCP OUTPUT]"))
		require.NotContains(t, msg.Content, secret)
		require.NotContains(t, msg.Content, "read_tool_output")
	}
}
