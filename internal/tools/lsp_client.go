package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"

	"github.com/packetcode/packetcode/internal/procrun"
)

// Powernap's generated bindings plus a bounded transport. The server must
// run in PacketCode's process tree with a filtered environment. It cannot
// issue edits, commands, or arbitrary callbacks to PacketCode.
const (
	maxLSPFrame  = 2 << 20
	maxLSPStream = 12 << 20
	maxLSPHeader = 8 << 10
)

var errLSPProtocol = errors.New("invalid language server reply")

type lspMessage struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Error   json.RawMessage `json:"error"`
	Result  json.RawMessage `json:"result"`
}

type languageClient struct {
	in     io.Writer
	out    *bufio.Reader
	nextID int
	target protocol.DocumentURI
}

func (c *languageClient) send(fields map[string]any) error {
	fields["jsonrpc"] = "2.0"
	b, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintf(c.in, "Content-Length: %d\r\n\r\n", len(b)); err != nil {
		return err
	}
	_, err = c.in.Write(b)
	return err
}

func (c *languageClient) notify(method string, params any) error {
	return c.send(map[string]any{"method": method, "params": params})
}

func (c *languageClient) read() (lspMessage, error) {
	var msg lspMessage
	length := -1
	for total := 0; ; {
		line, err := c.out.ReadSlice('\n')
		if err != nil {
			return msg, err
		}
		total += len(line)
		if total > maxLSPHeader {
			return msg, errLSPProtocol
		}
		if len(bytes.TrimSpace(line)) == 0 {
			break
		}
		key, value, ok := strings.Cut(string(line), ":")
		if !ok {
			return msg, errLSPProtocol
		}
		if strings.EqualFold(key, "Content-Length") {
			if length != -1 {
				return msg, errLSPProtocol
			}
			length, err = strconv.Atoi(strings.TrimSpace(value))
			if err != nil || length < 1 || length > maxLSPFrame {
				return msg, errLSPProtocol
			}
		}
	}
	if length <= 0 {
		return msg, errLSPProtocol
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(c.out, body); err != nil {
		return msg, err
	}
	if err := json.Unmarshal(body, &msg); err != nil || msg.Version != "2.0" {
		return msg, errLSPProtocol
	}
	return msg, nil
}

func (c *languageClient) reply(m lspMessage) error {
	fields := map[string]any{"id": m.ID}
	switch m.Method {
	case "workspace/configuration":
		var req struct{ Items []json.RawMessage }
		if json.Unmarshal(m.Params, &req) != nil || len(req.Items) > 128 {
			return errLSPProtocol
		}
		fields["result"] = make([]any, len(req.Items))
	case "window/workDoneProgress/create":
		fields["result"] = nil
	default:
		fields["error"] = map[string]any{"code": -32601, "message": "Method not supported"}
	}
	return c.send(fields)
}

// An empty method waits for a push diagnostic notification for this one
// document. Other calls consume only the response to their own request.
func (c *languageClient) request(method string, params any) (json.RawMessage, error) {
	if method != "" {
		c.nextID++
		if err := c.send(map[string]any{"id": c.nextID, "method": method, "params": params}); err != nil {
			return nil, err
		}
	}
	for {
		m, err := c.read()
		if err != nil {
			return nil, err
		}
		switch {
		case m.Method != "" && len(m.ID) > 0:
			if err := c.reply(m); err != nil {
				return nil, err
			}
		case method == "" && m.Method == "textDocument/publishDiagnostics":
			var report struct {
				URI         protocol.DocumentURI
				Version     *int32
				Diagnostics json.RawMessage
			}
			if json.Unmarshal(m.Params, &report) == nil && report.URI == c.target && (report.Version == nil || *report.Version == 1) {
				return report.Diagnostics, nil
			}
		case m.Method == "" && method != "" && string(m.ID) == strconv.Itoa(c.nextID):
			if len(m.Error) > 0 || len(m.Result) == 0 {
				return nil, errLSPProtocol
			}
			return m.Result, nil
		}
	}
}

func (c *languageClient) query(root string, doc protocol.TextDocumentItem, p languageQuery) (json.RawMessage, error) {
	rootURI := protocol.URIFromPath(root)
	params := map[string]any{
		"processId": os.Getpid(), "rootUri": rootURI,
		"workspaceFolders": []protocol.WorkspaceFolder{{URI: string(rootURI), Name: "project"}},
		"capabilities": map[string]any{
			"workspace": map[string]any{"configuration": true},
			"general":   map[string]any{"positionEncodings": []string{"utf-16"}},
			"textDocument": map[string]any{
				"publishDiagnostics": map[string]any{"versionSupport": true},
				"diagnostic":         map[string]any{"dynamicRegistration": false},
			},
		},
	}
	result, err := c.request("initialize", params)
	if err != nil {
		return nil, err
	}
	var init struct {
		Capabilities *struct {
			DiagnosticProvider json.RawMessage
			PositionEncoding   string
		}
	}
	if json.Unmarshal(result, &init) != nil || init.Capabilities == nil ||
		(init.Capabilities.PositionEncoding != "" && init.Capabilities.PositionEncoding != "utf-16") {
		return nil, errLSPProtocol
	}
	if err := c.notify("initialized", struct{}{}); err != nil {
		return nil, err
	}
	if err := c.notify("textDocument/didOpen", protocol.DidOpenTextDocumentParams{TextDocument: doc}); err != nil {
		return nil, err
	}
	args := map[string]any{"textDocument": protocol.TextDocumentIdentifier{URI: doc.URI}}
	if p.Action == "diagnostics" {
		pull := init.Capabilities.DiagnosticProvider
		if len(pull) == 0 || string(pull) == "false" || string(pull) == "null" {
			return c.request("", nil)
		}
		raw, err := c.request("textDocument/diagnostic", args)
		if err != nil {
			return nil, err
		}
		var report struct {
			Kind  string
			Items json.RawMessage
		}
		if json.Unmarshal(raw, &report) != nil || report.Kind != "full" {
			return nil, errLSPProtocol
		}
		return report.Items, nil
	}
	if p.Action == "symbols" {
		return c.request("textDocument/documentSymbol", args)
	}
	if p.Action == "references" {
		args["context"] = map[string]bool{"includeDeclaration": true}
	}
	args["position"] = protocol.Position{Line: uint32(p.Line - 1), Character: uint32(p.Column - 1)}
	return c.request("textDocument/"+p.Action, args)
}

// Each invocation owns a short-lived process. Closing both pipes also
// interrupts a stalled read or write if a descendant inherited a handle.
func runLanguageQuery(ctx context.Context, cmd *exec.Cmd, doc protocol.TextDocumentItem, p languageQuery) (json.RawMessage, error) {
	procrun.ConfigureTrackedTreeCancel(cmd)
	// Context cancellation may race startup or normal shutdown. Finish
	// registration first and consume the Windows job handle exactly once.
	tracked := make(chan struct{})
	kill := cmd.Cancel
	cmd.Cancel = sync.OnceValue(func() error {
		<-tracked
		return kill()
	})
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	defer out.Close()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	err = procrun.TrackTree(cmd)
	close(tracked)
	if err != nil {
		_ = cmd.Cancel()
		_ = cmd.Wait()
		_ = procrun.ReleaseTree(cmd)
		return nil, err
	}
	interrupt := func() { _ = out.Close(); _ = in.Close() }
	stop := context.AfterFunc(ctx, interrupt)
	defer stop()
	c := &languageClient{in: in, out: bufio.NewReader(io.LimitReader(out, maxLSPStream)), target: doc.URI}
	raw, err := c.query(cmd.Dir, doc, p)
	// Offer clean shutdown, but do not let a server that ignores shutdown
	// keep the caller blocked until the full request deadline.
	timer := time.AfterFunc(300*time.Millisecond, interrupt)
	if err == nil && ctx.Err() == nil {
		if _, shutErr := c.request("shutdown", nil); shutErr == nil {
			_ = c.notify("exit", nil)
		}
	}
	timer.Stop()
	interrupt()
	_ = cmd.Cancel()
	_ = cmd.Wait()
	_ = procrun.ReleaseTree(cmd)
	return raw, err
}
