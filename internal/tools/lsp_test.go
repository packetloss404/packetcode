package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/redact"
)

func TestLSPToolsLocalScopeAndFallback(t *testing.T) {
	r := NewRegistry()
	root := t.TempDir()
	RegisterLanguageTools(r, root, false, nil)
	check, ok := r.Get("lsp_diagnostics")
	require.True(t, ok)
	nav, ok := r.Get("lsp_navigation")
	require.True(t, ok)
	for _, tool := range r.All() {
		require.True(t, tool.RequiresApproval())
		require.True(t, json.Valid(tool.Schema()))
	}
	run := func(tool Tool, req string) ToolResult {
		result, err := tool.Execute(t.Context(), json.RawMessage(req))
		require.NoError(t, err)
		return result
	}
	t.Setenv("PATH", t.TempDir())
	require.NoError(t, os.WriteFile(filepath.Join(root, "module.py"), []byte("foo = 1\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".env.py"), []byte("secret"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "data.py"), []byte{0, 1, 2}, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "huge.py"), bytes.Repeat([]byte("x"), maxCodeIntelFileBytes+1), 0600))
	fallback := run(check, `{"path":"module.py"}`)
	require.False(t, fallback.IsError)
	require.False(t, fallback.Metadata["available"].(bool))
	for _, name := range []string{"../module.py", "data.py", "huge.py", ".env.py", ""} {
		require.True(t, run(check, fmt.Sprintf(`{"path":%q}`, name)).IsError, name)
	}
	outside := filepath.Join(t.TempDir(), "outside.go")
	require.NoError(t, os.WriteFile(outside, []byte("package demo"), 0600))
	if os.Symlink(outside, filepath.Join(root, "link.go")) == nil {
		require.True(t, run(check, `{"path":"link.go"}`).IsError)
	}
	for _, req := range []string{`{"action":"rename","path":"module.py"}`, `{"action":"definition","path":"module.py"}`, `{"action":"references","path":"module.py","line":-1,"column":3}`} {
		require.True(t, run(nav, req).IsError)
	}
}

func TestLSPCommandTrustAndEnvironment(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	// Exercise the macOS /private/tmp path pattern on every platform.
	outside := filepath.Join(t.TempDir(), "private", "tmp")
	require.NoError(t, os.MkdirAll(outside, 0700))
	name := "gopls"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	untrusted := filepath.Join(root, name)
	require.NoError(t, os.WriteFile(untrusted, []byte("local"), 0700))
	t.Setenv("PATH", strings.Join([]string{root, ".", outside}, string(os.PathListSeparator)))
	const credentialKey = "PACKETCODE_PROVIDER_API_KEY"
	const credentialValue = "packetcode-test-only-lsp-secret-79a6"
	t.Setenv(credentialKey, credentialValue)
	spec := languageServers[".go"]
	require.Nil(t, spec.command(t.Context(), root))
	safe := filepath.Join(outside, name)
	if os.Symlink(untrusted, safe) == nil {
		require.Nil(t, spec.command(t.Context(), root))
		require.NoError(t, os.Remove(safe))
	}
	require.NoError(t, os.WriteFile(safe, []byte("trusted"), 0700))
	cmd := spec.command(t.Context(), root)
	require.NotNil(t, cmd)
	require.Equal(t, safe, cmd.Path)
	require.Contains(t, cmd.Env, "PATH="+outside)
	for _, entry := range cmd.Env {
		key, value, _ := strings.Cut(entry, "=")
		require.False(t, strings.EqualFold(key, credentialKey), "language server inherited %s", credentialKey)
		require.False(t, strings.Contains(value, credentialValue), "credential leaked through %s", key)
	}
}

func TestLSPFrameBounds(t *testing.T) {
	for _, frame := range []string{
		"Content-Length: -1\r\n\r\n",
		"Content-Length: 2147483647\r\n\r\n",
		"Content-Length: 1\r\nContent-Length: 1\r\n\r\n1",
		"Content-Length: 5\r\n\r\n{}",
		"Content-Length: 2\r\n\r\n{}",
		strings.Repeat("a", maxLSPHeader+1),
	} {
		c := languageClient{out: bufio.NewReader(strings.NewReader(frame))}
		_, err := c.read()
		require.Error(t, err)
	}
}

func TestLSPServerProcess(t *testing.T) {
	// A real subprocess exercises pipe lifetime, cancellation and framing
	// without depending on any installed language server.
	if len(os.Args) < 2 || os.Args[len(os.Args)-2] != "--lsp-helper" {
		return
	}
	mode := os.Args[len(os.Args)-1]
	if mode == "stall" {
		time.Sleep(15 * time.Second)
		return
	}
	c := languageClient{in: os.Stdout, out: bufio.NewReader(os.Stdin)}
	read := func() lspMessage { msg, err := c.read(); require.NoError(t, err); return msg }
	send := func(body map[string]any) { require.NoError(t, c.send(body)) }
	init := read()
	require.Equal(t, "initialize", init.Method)
	caps := map[string]any{}
	if mode == "pull" {
		caps["diagnosticProvider"] = map[string]any{"workspaceDiagnostics": false}
	}
	send(map[string]any{"id": init.ID, "result": map[string]any{"capabilities": caps}})
	require.Equal(t, "initialized", read().Method)
	open := read()
	require.Equal(t, "textDocument/didOpen", open.Method)
	var doc protocol.DidOpenTextDocumentParams
	require.NoError(t, json.Unmarshal(open.Params, &doc))
	require.Equal(t, "python", string(doc.TextDocument.LanguageID))
	require.Equal(t, "x = 'a'", doc.TextDocument.Text)
	uri := doc.TextDocument.URI
	var req lspMessage
	if mode != "push" {
		req = read()
	}
	send(map[string]any{"id": "no", "method": "workspace/applyEdit", "params": map[string]any{}})
	reject := read()
	require.Contains(t, string(reject.Error), "-32601")
	send(map[string]any{"id": 32, "method": "workspace/configuration", "params": map[string]any{"items": []any{"a", "b"}}})
	require.JSONEq(t, "[null,null]", string(read().Result))
	reports := []any{
		map[string]any{"message": "bad type fixture-key \u001b[31m", "severity": 1, "range": protocol.Range{Start: protocol.Position{Line: 1, Character: 2}}},
		map[string]any{"message": "second diagnostic", "severity": 2},
	}
	switch mode {
	case "push":
		send(map[string]any{"method": "textDocument/publishDiagnostics", "params": map[string]any{
			"uri": "file:///elsewhere.py", "version": 1, "diagnostics": []any{},
		}})
		send(map[string]any{"method": "textDocument/publishDiagnostics", "params": map[string]any{"uri": uri, "version": 4, "diagnostics": []any{}}})
		send(map[string]any{"method": "textDocument/publishDiagnostics", "params": map[string]any{"uri": uri, "version": 1, "diagnostics": reports}})
	case "pull":
		require.Equal(t, "textDocument/diagnostic", req.Method)
		send(map[string]any{"id": req.ID, "result": map[string]any{"kind": "full", "items": reports}})
	case "references", "definition":
		require.Equal(t, "textDocument/"+mode, req.Method)
		var position protocol.TextDocumentPositionParams
		require.NoError(t, json.Unmarshal(req.Params, &position))
		require.Equal(t, protocol.Position{Line: 1, Character: 3}, position.Position)
		location := protocol.Location{URI: uri, Range: protocol.Range{Start: position.Position}}
		if mode == "definition" {
			send(map[string]any{"id": req.ID, "result": location})
		} else {
			send(map[string]any{"id": req.ID, "result": []protocol.Location{location, {URI: "file:///do-not-share.go"}}})
		}
	case "symbols":
		require.Equal(t, "textDocument/documentSymbol", req.Method)
		send(map[string]any{"id": req.ID, "result": []protocol.DocumentSymbol{{Name: "Class", Children: []protocol.DocumentSymbol{{Name: "func"}}}}})
	}
	shut := read()
	require.Equal(t, "shutdown", shut.Method)
	send(map[string]any{"id": shut.ID, "result": nil})
	require.Equal(t, "exit", read().Method)
}

func TestLSPWireAndRender(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	path := filepath.Join(root, "demo a.py")
	require.NoError(t, os.WriteFile(path, []byte("x = 'a'"), 0600))
	doc := protocol.TextDocumentItem{URI: protocol.URIFromPath(path), Text: "x = 'a'", Version: 1, LanguageID: "python"}
	spec := languageServers[".py"]
	tool := LanguageTool{root: root, filter: redact.New("fixture-key")}
	for _, mode := range []string{"push", "pull", "definition", "references", "symbols", "stall"} {
		t.Run(mode, func(t *testing.T) {
			q := languageQuery{Action: mode, Line: 2, Column: 4}
			timeout := 10 * time.Second
			if mode == "push" || mode == "pull" {
				q.Action = "diagnostics"
				q.MaxResults = 1
			}
			if mode == "stall" {
				timeout = 150 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestLSPServerProcess$", "--", "--lsp-helper", mode)
			cmd.Dir = root
			raw, err := runLanguageQuery(ctx, cmd, doc, q)
			require.NotNil(t, cmd.ProcessState)
			if mode == "stall" {
				require.Error(t, err)
				require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
				return
			}
			require.NoError(t, err)
			result := tool.render(root, path, spec, q, raw)
			require.True(t, result.Metadata["available"].(bool), result.Content)
			switch mode {
			case "push", "pull":
				require.Equal(t, 1, result.Metadata["diagnostic_count"])
				require.Contains(t, result.Content, "demo a.py:2:3 error bad type")
				require.Contains(t, result.Content, "results truncated")
				require.NotContains(t, result.Content, "fixture-key")
				require.NotContains(t, result.Content, "\x1b")
				require.NotContains(t, result.Content, "second diagnostic")
			case "definition", "references":
				require.Equal(t, 1, result.Metadata["result_count"])
				require.Contains(t, result.Content, "demo a.py:2:4")
				require.NotContains(t, result.Content, "do-not-share")
			case "symbols":
				require.Contains(t, result.Content, "Class")
				require.Contains(t, result.Content, "func")
			}
		})
	}
}

func TestLSPHugeDiagnosticKeepsEvidence(t *testing.T) {
	root := t.TempDir()
	raw, err := json.Marshal([]protocol.Diagnostic{{Message: "Type mismatch " + strings.Repeat("界", 70000)}})
	require.NoError(t, err)
	result := (&LanguageTool{root: root}).render(root, filepath.Join(root, "demo.go"), languageServers[".go"], languageQuery{Action: "diagnostics"}, raw)
	require.Equal(t, 1, result.Metadata["diagnostic_count"])
	require.Equal(t, true, result.Metadata["truncated"])
	require.Contains(t, result.Content, "Type mismatch")
	require.Less(t, len(result.Content), maxCodeIntelOutput)
}

func TestLSPInstalledGopls(t *testing.T) {
	if os.Getenv("PACKETCODE_TEST_GOPLS") != "1" {
		t.Skip("opt-in local gopls check")
	}
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.invalid/demo\n\ngo 1.24\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "demo.go"), []byte("package demo\nvar bad int = \"text\"\n"), 0600))
	tool := LanguageTool{root: root}
	res, err := tool.Execute(t.Context(), json.RawMessage(`{"path":"demo.go"}`))
	require.NoError(t, err)
	require.Contains(t, res.Content, "demo.go:2:")
	require.Contains(t, res.Content, "int")
}
