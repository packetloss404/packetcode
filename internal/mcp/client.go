package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/packetcode/packetcode/internal/diaglog"
	"github.com/packetcode/packetcode/internal/procrun"
	"github.com/packetcode/packetcode/internal/redact"
)

// defaultInitTimeoutSec is the fall-back timeout applied to initialize,
// tools/list, and tools/call when ServerConfig.TimeoutSec is zero or negative.
const defaultInitTimeoutSec = 10

// ServerInfo is the inner serverInfo block of an initialize response.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// initializeResult mirrors the MCP `initialize` response.
type initializeResult struct {
	ProtocolVersion string                     `json:"protocolVersion"`
	Capabilities    map[string]json.RawMessage `json:"capabilities"`
	ServerInfo      ServerInfo                 `json:"serverInfo"`
}

// ServerTool is a single entry from a tools/list response.
type ServerTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	resource    string
}

// toolsListResult mirrors the MCP `tools/list` response.
type toolsListResult struct {
	Tools      []ServerTool    `json:"tools"`
	NextCursor json.RawMessage `json:"nextCursor"`
}

// ContentItem is one entry from a tools/call result content array. Only
// type=="text" is decoded; other types are flattened by the adapter.
type ContentItem struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// ToolCallResult is the decoded payload of a successful tools/call
// response. The adapter flattens Content into a tools.ToolResult.
type ToolCallResult struct {
	Content []ContentItem `json:"content"`
	IsError bool          `json:"isError"`
}

// rpcResponse is what the reader goroutine ships through pending channels.
type rpcResponse struct {
	Result json.RawMessage
	Err    error
}

// Client drives a single MCP server over stdio or Streamable HTTP. Public methods are
// safe for concurrent use.
type Client struct {
	name    string
	remote  *httpTransport
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	logFile *os.File
	wmu     sync.Mutex // serialises stdin writes
	nextID  atomic.Int64
	pending sync.Map // map[int64]chan rpcResponse
	// Publish liveness and the best known reason together. A reader may
	// report a pending exit, but never a dead client with a nil reason.
	death atomic.Pointer[clientDeath]
	// reaped is closed once the child has been waited on and the authoritative
	// exit reason stored, or when the reader finishes for a pipe-only client.
	reaped         chan struct{}
	serverInfo     ServerInfo
	tools          []ServerTool
	callTimeout    time.Duration
	resourceFilter *redact.Filter
	timedOut       atomic.Bool
}

// NewClient spawns the configured server, performs the MCP handshake
// (initialize → notifications/initialized → tools/list), and returns the
// fully connected client. Any failure during handshake kills the child
// process before returning.
func NewClient(ctx context.Context, cfg ServerConfig, logDir string, info ClientInfo) (*Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg.RemoteHTTP != nil {
		return newHTTPClient(ctx, cfg, info)
	}
	cmd, stdin, stdout, logFile, err := spawnServerProcess(cfg, logDir)
	if err != nil {
		return nil, err
	}

	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	if cfg.TimeoutSec <= 0 {
		timeout = defaultInitTimeoutSec * time.Second
	}

	c, err := newClientFromIO(ctx, cfg.Name, stdin, stdout, logFile, cmd, timeout, timeout, info)
	if err != nil {
		diaglog.L().Warn("mcp.spawn", "server", cfg.Name, "command", cfg.Command, "pid", cmd.Process.Pid, "error", err.Error())
		return nil, err
	}
	var secrets []string
	for _, value := range cfg.Env {
		secrets = append(secrets, value)
	}
	for _, value := range selectedEnv(os.Environ(), cfg.EnvFrom) {
		secrets = append(secrets, value)
	}
	c.resourceFilter = redact.New(secrets...)
	diaglog.L().Info("mcp.spawn", "server", cfg.Name, "command", cfg.Command, "pid", c.PID(),
		"tools", len(c.tools), "server_name", c.serverInfo.Name, "server_version", c.serverInfo.Version)
	return c, nil
}

// newClientFromIO owns the pipes, log and child through handshake and
// shutdown. Tests can supply in-memory pipes without a child process.
func newClientFromIO(ctx context.Context, name string, stdin io.WriteCloser, stdout io.ReadCloser, logFile *os.File, cmd *exec.Cmd, initTimeout, callTimeout time.Duration, info ClientInfo) (*Client, error) {
	c := &Client{
		name:        name,
		cmd:         cmd,
		stdin:       stdin,
		stdout:      stdout,
		logFile:     logFile,
		callTimeout: callTimeout,
		reaped:      make(chan struct{}),
	}
	if cmd != nil {
		go c.readerLoop()
		go c.reaperLoop()
	} else {
		go func() {
			defer close(c.reaped)
			c.readerLoop()
		}()
	}
	if err := c.handshake(ctx, initTimeout, info); err != nil {
		defer c.closeLogFile()
		if cmd == nil {
			c.markDead(err)
			_ = c.stdout.Close()
		} else if stopErr := c.killAndWait(2 * time.Second); stopErr != nil {
			return nil, errors.Join(err, stopErr)
		}
		return nil, err
	}
	return c, nil
}

func (c *Client) handshake(ctx context.Context, timeout time.Duration, info ClientInfo) error {
	initCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	initParams := map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    info.Name,
			"version": info.Version,
		},
	}
	raw, err := c.callTimed(initCtx, "initialize", initParams)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("initialize timeout")
		}
		return fmt.Errorf("initialize: %w", err)
	}
	var ir initializeResult
	if err := json.Unmarshal(raw, &ir); err != nil {
		return fmt.Errorf("decode initialize result: %w", err)
	}
	_, hasTools := ir.Capabilities["tools"]
	var resources map[string]json.RawMessage
	hasResources := json.Unmarshal(ir.Capabilities["resources"], &resources) == nil && resources != nil
	if !hasTools && !hasResources {
		return fmt.Errorf("server does not expose tools")
	}
	if ir.ProtocolVersion != ProtocolVersion {
		return fmt.Errorf("unsupported protocol version %q (want %q)", ir.ProtocolVersion, ProtocolVersion)
	}
	c.serverInfo = ir.ServerInfo

	// notifications/initialized — fire-and-forget.
	if err := c.writeContext(initCtx, newNotification("notifications/initialized", map[string]any{})); err != nil {
		return fmt.Errorf("notifications/initialized: %w", err)
	}

	listCtx, cancelList := context.WithTimeout(ctx, timeout)
	defer cancelList()
	if hasTools {
		if err := c.stdioCatalog(listCtx); err != nil {
			return err
		}
	}
	if hasResources {
		return c.addResourceTools()
	}
	return nil
}

// Name returns the configured server name.
func (c *Client) Name() string { return c.name }

// Tools returns the cached tool list captured at handshake time.
func (c *Client) Tools() []ServerTool {
	out := make([]ServerTool, len(c.tools))
	copy(out, c.tools)
	for i := range out {
		out[i].InputSchema = slices.Clone(out[i].InputSchema)
	}
	return out
}

// ServerInfo returns the server info captured at initialize time.
func (c *Client) ServerInfo() ServerInfo { return c.serverInfo }

// PID returns zero for remote clients, or the child process pid if known.
func (c *Client) PID() int {
	if c.remote != nil {
		return 0
	}
	if c.cmd == nil || c.cmd.Process == nil {
		return -1
	}
	return c.cmd.Process.Pid
}

type clientDeath struct{ reason error }

// IsAlive reports whether the client has yet to observe a terminal failure.
func (c *Client) IsAlive() bool { return c.death.Load() == nil }

// DeathReason returns the error recorded when the client was marked dead, or
// nil if still alive.
//
// Non-blocking, and therefore possibly incomplete: between the reader seeing
// stdout close and the reaper collecting the exit status, this reports the
// bare "server exited". That is deliberate -- the alternative is reporting a
// cause that is not the cause. Callers that want the exit status should use
// DeathReasonWithin.
func (c *Client) DeathReason() error {
	if v := c.death.Load(); v != nil {
		return v.reason
	}
	return nil
}

// DeathReasonWithin is DeathReason, waiting up to d for the child to be reaped
// so the exit status is included.
//
// Diagnostics use this: a human asking why a server died can afford to wait a
// few milliseconds, and the gap is normally that small -- the reaper is already
// blocked in Wait when stdout closes. The bound exists for the pathological
// case of a child that closes its output and lingers; there, the honest answer
// is the one already recorded, that the server stopped talking.
//
// Returns nil while the client is alive, exactly like DeathReason.
func (c *Client) DeathReasonWithin(d time.Duration) error {
	if c.IsAlive() {
		return nil
	}
	if c.cmd != nil && c.reaped != nil {
		select {
		case <-c.reaped:
		default:
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-c.reaped:
			case <-timer.C:
			}
		}
	}
	return c.DeathReason()
}

// CallTool invokes tools/call against the server and decodes the result.
// Returns ErrServerExited if the server exits before responding.
func (c *Client) CallTool(ctx context.Context, name string, args json.RawMessage) (ToolCallResult, error) {
	if c.remote != nil {
		r, err := c.callRemote(ctx, name, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		return ToolCallResult{Content: []ContentItem{{Type: "text", Text: r.Content}}, IsError: r.IsError}, nil
	}
	if !c.IsAlive() {
		return ToolCallResult{}, ErrServerExited
	}
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	if !json.Valid(args) {
		return ToolCallResult{}, fmt.Errorf("invalid MCP tool arguments JSON")
	}
	params := map[string]any{
		"name":      name,
		"arguments": json.RawMessage(args),
	}
	timeout := c.callTimeout
	if timeout <= 0 {
		timeout = defaultInitTimeoutSec * time.Second
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	raw, err := c.callTimed(callCtx, "tools/call", params)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil && errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			c.timedOut.Store(true)
			return ToolCallResult{}, fmt.Errorf("%w after %s", ErrToolCallTimeout, timeout)
		}
		return ToolCallResult{}, err
	}
	var res ToolCallResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return ToolCallResult{}, fmt.Errorf("decode tools/call result: %w", err)
	}
	c.timedOut.Store(false)
	return res, nil
}

// callTimed sends a request and blocks for the matching response or
// ctx.Done(). It guarantees pending-map cleanup on every exit path.
func (c *Client) callTimed(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan rpcResponse, 1)
	c.pending.Store(id, ch)
	defer c.pending.Delete(id)

	req := newRequest(id, method, params)
	if err := c.writeContext(ctx, req); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !c.IsAlive() {
			return nil, ErrServerExited
		}
		return nil, err
	}

	select {
	case resp := <-ch:
		if resp.Err != nil {
			return nil, resp.Err
		}
		return resp.Result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// write bounds notifications and server-request replies as well as calls.
func (c *Client) write(msg any) error {
	timeout := c.callTimeout
	if timeout <= 0 {
		timeout = defaultInitTimeoutSec * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return c.writeContext(ctx, msg)
}

// A server that stops reading stdin can fill its pipe before the response
// wait begins. Cancellation must cover both the write lock and the write.
// A partial JSON frame cannot safely be retried, so abort that transport.
func (c *Client) writeContext(ctx context.Context, msg any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		c.wmu.Lock()
		defer c.wmu.Unlock()
		if err := ctx.Err(); err != nil {
			done <- err
			return
		}
		done <- writeLine(c.stdin, msg)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		if c.cmd != nil && c.cmd.Process != nil {
			_ = procrun.KillTree(c.cmd)
		}
		c.markDead(eofExit(ctx.Err()))
		if c.stdout != nil {
			_ = c.stdout.Close()
		}
		c.flushPendingExited()
		return ctx.Err()
	}
}

// readerLoop is the per-client reader goroutine. It dispatches responses
// by id, replies method-not-found to server-initiated requests, ignores
// notifications, and on EOF closes pending channels with ErrServerExited.
func (c *Client) readerLoop() {
	scanner := newScanner(c.stdout)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		// Peek to discriminate between response (has id, no method) and
		// request/notification (has method).
		var probe struct {
			ID     json.RawMessage `json:"id,omitempty"`
			Method string          `json:"method,omitempty"`
			Result json.RawMessage `json:"result,omitempty"`
			Error  *ErrorObj       `json:"error,omitempty"`
		}
		if err := json.Unmarshal(line, &probe); err != nil {
			// Drop garbage lines silently — log file already captures
			// stderr, and we don't want a malformed message to kill
			// the client.
			continue
		}
		switch {
		case probe.Method == "" && len(probe.ID) > 0:
			// Response to one of our requests.
			id, err := numericID(probe.ID)
			if err != nil {
				continue
			}
			c.deliverResponse(id, probe.Result, probe.Error)
		case probe.Method != "" && len(probe.ID) > 0:
			// Server-initiated request — refuse politely.
			c.replyMethodNotFound(probe.ID)
		default:
			// Notification — silently ignore.
		}
	}
	// EOF or scanner error → mark dead and unblock all pending callers.
	err := scanner.Err()
	if err == nil {
		err = io.EOF
	}
	c.markDead(exitReasonFromRead(err, c.cmd != nil))
	c.flushPendingExited()
}

func numericID(raw json.RawMessage) (int64, error) {
	var n json.Number
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, err
	}
	return n.Int64()
}

// eofExit produces a death-reason error that wraps both ErrServerExited
// and the underlying io error. closeExitErr inspects the chain to
// decide whether the exit was clean (EOF after stdin close).
func eofExit(underlying error) error {
	return &serverExitError{underlying: underlying}
}

// exitReasonFromRead classifies the error that ended the reader loop.
//
// EOF on stdout is not a cause of death, it is the first symptom, and
// recording it as the cause is worse than recording nothing: "exited: EOF"
// reads like an explanation and displaces the real one. When there is still
// a child to reap, the reason is left provisional and the reaper replaces it
// with the exit status.
//
// os.ErrClosed is the same symptom wearing a different coat. os/exec closes
// the pipes it created once Wait sees the child exit, so a read still in
// flight fails with "file already closed" instead of reporting EOF -- the
// scanner simply lost a race with reaperLoop. It says nothing about the
// server's health, and because markDead is first-writer-wins, recording it
// as the cause makes it stick: the reaper's clean exit path cannot overwrite
// it, and Close then reports a shutdown failure for a server that stopped
// perfectly normally. That is the whole of the intermittent
// TestManager_Shutdown_AllClients failure.
//
// Any other scanner error is kept, because that one really is what happened
// to the stream and the reaper's status does not describe it.
func exitReasonFromRead(err error, haveChild bool) error {
	if haveChild && (errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed)) {
		return pendingExit()
	}
	return eofExit(err)
}

// DeathReasonWait is how long a diagnostic should wait for a dying server's
// exit status. The gap between stdout closing and cmd.Wait returning is
// normally sub-millisecond -- the reaper is already blocked in Wait when the
// pipe closes -- so this is a bound on the pathological case of a child that
// stops talking and lingers, not a delay anyone pays in the normal one.
const DeathReasonWait = 2 * time.Second

// pendingExit is the reason recorded when the server is known to be gone but
// its exit status has not been collected yet. It renders as the bare sentinel
// -- "server exited" -- because that is all that is known, and the reaper
// replaces it with the real status.
func pendingExit() error {
	return &serverExitError{pending: true}
}

// serverExitError is the structured error recorded by the
// reader goroutine. Its Unwrap chain visits ErrServerExited first
// (via errors.Is) and the underlying io error second.
type serverExitError struct {
	underlying error
	// pending marks a reason recorded before the child was reaped, so the
	// exit status is not in it yet. See pendingExit.
	pending bool
}

func (e *serverExitError) Error() string {
	if e.underlying == nil {
		return ErrServerExited.Error()
	}
	return ErrServerExited.Error() + ": " + e.underlying.Error()
}

// Is matches both the sentinel and any wrapped underlying error.
func (e *serverExitError) Is(target error) bool {
	if target == ErrServerExited {
		return true
	}
	if e.underlying == nil {
		return false
	}
	return errors.Is(e.underlying, target)
}

// Unwrap returns the underlying io error so callers can errors.Is(err, io.EOF).
func (e *serverExitError) Unwrap() error { return e.underlying }

// deliverResponse forwards the result/error pair to the channel awaiting
// the matching id, then deletes the entry. A missing entry (already
// timed out / cancelled) is silently dropped.
func (c *Client) deliverResponse(id int64, result json.RawMessage, errObj *ErrorObj) {
	v, ok := c.pending.LoadAndDelete(id)
	if !ok {
		return
	}
	ch, ok := v.(chan rpcResponse)
	if !ok {
		return
	}
	resp := rpcResponse{Result: result}
	if errObj != nil {
		resp.Err = errObj
	}
	select {
	case ch <- resp:
	default:
	}
}

// replyMethodNotFound writes a JSON-RPC error response refusing the
// server's request.
func (c *Client) replyMethodNotFound(id json.RawMessage) {
	resp := Response{
		JSONRPC: JSONRPCVersion,
		ID:      append(json.RawMessage(nil), id...),
		Error: &ErrorObj{
			Code:    ErrCodeMethodNotFound,
			Message: "method not supported",
		},
	}
	_ = c.write(resp)
}

// flushPendingExited delivers ErrServerExited to every channel still in
// the pending map and removes them.
func (c *Client) flushPendingExited() {
	c.pending.Range(func(k, v any) bool {
		c.pending.Delete(k)
		ch, ok := v.(chan rpcResponse)
		if !ok {
			return true
		}
		select {
		case ch <- rpcResponse{Err: ErrServerExited}:
		default:
		}
		return true
	})
}

// markDead sets the dead flag and the reason. Idempotent. Closing
// stdin here unblocks any goroutine stuck in c.write() so its CallTool
// returns ErrServerExited promptly instead of hanging forever.
func (c *Client) markDead(err error) {
	if err == nil {
		err = ErrServerExited
	}
	if c.death.CompareAndSwap(nil, &clientDeath{reason: err}) && c.stdin != nil {
		_ = c.stdin.Close()
	}
}

// reaperLoop calls cmd.Wait so the child is reaped on exit and we get
// the exit status to surface via DeathReason.
func (c *Client) reaperLoop() {
	if c.cmd == nil {
		return
	}
	// Closed on every exit path, including a Wait that fails: a caller waiting
	// for the authoritative reason must never wait for one that is not coming.
	defer close(c.reaped)
	err := c.cmd.Wait()
	_ = procrun.ReleaseTree(c.cmd)
	if err == nil {
		c.markDead(eofExit(io.EOF))
	} else {
		c.markDead(eofExit(err))
		c.death.Store(&clientDeath{reason: eofExit(err)})
	}
	c.flushPendingExited()
}

// Close shuts the client down: close stdin (canonical MCP shutdown
// signal), wait for the reaper up to timeout, otherwise SIGKILL and
// wait briefly more. Closes the log file. Returns the wait error if
// the child exited with non-zero status, or a timeout error if the
// process refused to die.
func (c *Client) Close(timeout time.Duration) error {
	if c.remote != nil {
		return c.closeRemote(timeout)
	}
	defer c.closeLogFile()
	// EOF makes the transport unusable immediately. It does not mean the
	// child has exited, or that Wait and process tree cleanup have finished.
	alive := c.IsAlive()
	if alive {
		_ = c.stdin.Close()
	}
	select {
	case <-c.reaped:
		if !alive {
			return nil
		}
	case <-time.After(timeout):
		if c.cmd == nil {
			_ = c.stdout.Close()
			c.markDead(eofExit(context.DeadlineExceeded))
			return fmt.Errorf("mcp: server %q did not close stdout within %s", c.name, timeout)
		}
		if err := c.killAndWait(500 * time.Millisecond); err != nil {
			return err
		}
	}
	return closeExitErr(c.DeathReason())
}

// closeExitErr filters the death reason recorded by reaperLoop. A bare
// ErrServerExited (or one wrapping io.EOF) means the server shut down
// cleanly in response to our stdin close. A wrapped exec.ExitError or
// arbitrary other error is surfaced.
func closeExitErr(reason error) error {
	if reason == nil {
		return nil
	}
	if errors.Is(reason, io.EOF) {
		return nil
	}
	if reason == ErrServerExited {
		return nil
	}
	// A reason still awaiting the exit status is "we do not know yet", not
	// "it failed". Close waits for the reaper before asking, so this is
	// belt-and-braces; reporting a spurious close error would be worse than
	// the silence.
	var exit *serverExitError
	if errors.As(reason, &exit) && exit.pending {
		return nil
	}
	return reason
}

// killAndWait is used for failed handshakes and forced shutdown. Only
// reaperLoop calls Wait, even when cancellation already closed the pipes.
func (c *Client) killAndWait(timeout time.Duration) error {
	select {
	case <-c.reaped:
		return nil
	default:
	}
	_ = procrun.KillTree(c.cmd)
	_ = c.stdin.Close()
	select {
	case <-c.reaped:
		return nil
	case <-time.After(timeout):
		c.markDead(eofExit(context.DeadlineExceeded))
		_ = c.stdout.Close()
		return fmt.Errorf("mcp: server %q did not exit within %s after forced shutdown", c.name, timeout)
	}
}

func (c *Client) closeLogFile() {
	if c.logFile != nil {
		_ = c.logFile.Close()
	}
}
