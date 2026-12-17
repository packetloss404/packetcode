package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/tools"
)

// Never include validator inputs in diagnostics. Even a rejected URL or a
// malformed allowlist entry can contain credentials.
var errRemoteConfig = errors.New("invalid remote MCP trust settings or mixed stdio and HTTP configuration")

func ValidateRemoteConfig(sc ServerConfig) (*ValidatedRemoteHTTPTrust, error) {
	if sc.RemoteHTTP == nil || sc.Command != "" || len(sc.Args) != 0 || len(sc.Env) != 0 || len(sc.EnvFrom) != 0 {
		return nil, errRemoteConfig
	}
	v, err := ValidateRemoteHTTPTrust(*sc.RemoteHTTP)
	if err != nil || v.ServerName() != sc.Name || (sc.TimeoutSec != 0 && sc.TimeoutSec != int(v.Timeout()/time.Second)) {
		return nil, errRemoteConfig
	}
	return v, nil
}

// SafeRemoteOrigin deliberately excludes the endpoint path. Invalid
// definitions have no displayable origin.
func SafeRemoteOrigin(sc ServerConfig) string {
	v, err := ValidateRemoteConfig(sc)
	if err != nil || containsRemoteCredential(v.TargetOrigin(), remoteCredential(v)) {
		return ""
	}
	return v.TargetOrigin()
}

// SafeServerName masks invalid HTTP labels before they reach diagnostics or
// ACP. A credential pasted into a name can pass the alias character checks.
func SafeServerName(sc ServerConfig) string {
	if sc.RemoteHTTP == nil {
		return sc.Name
	}
	const invalid = "(invalid remote name)"
	if len(sc.Name) > maxRemoteServerNameBytes || !safeServerNameRE.MatchString(sc.Name) {
		return invalid
	}
	if sc.RemoteHTTP.CredentialMode == CredentialBearerEnv {
		name := strings.TrimSpace(sc.RemoteHTTP.CredentialEnv)
		if safeEnvNameRE.MatchString(name) && containsRemoteCredential(sc.Name, os.Getenv(name)) {
			return invalid
		}
	}
	return sc.Name
}

func containsRemoteCredential(text, secret string) bool {
	if secret != "" && text == secret {
		return true
	}
	if len(secret) < minRemoteCredentialBytes || len(secret) > maxRemoteCredentialBytes {
		return false
	}
	return redact.New(secret).Replace(text, "[REDACTED]") != text
}

func remoteCredential(v *ValidatedRemoteHTTPTrust) string {
	if v.CredentialMode() == CredentialBearerEnv {
		return os.Getenv(v.CredentialEnv())
	}
	return ""
}

func prepareRemoteConfig(sc ServerConfig) (*ValidatedRemoteHTTPTrust, string, error) {
	v, err := ValidateRemoteConfig(sc)
	if err != nil {
		return nil, "", err
	}
	secret := remoteCredential(v)
	if containsRemoteCredential(sc.Name+"\n"+sc.RemoteHTTP.Endpoint+"\n"+v.TargetOrigin(), secret) {
		return nil, "", errRemoteConfig
	}
	return v, secret, nil
}

// BindRemoteConfig lets doctor check the same configuration and credential
// as runtime without DNS resolution, opening a socket or starting a server.
func BindRemoteConfig(sc ServerConfig) (*BoundRemoteHTTPTrust, error) {
	v, secret, err := prepareRemoteConfig(sc)
	if err != nil {
		return nil, err
	}
	return v.BindRuntime(secret)
}

func newHTTPClient(ctx context.Context, sc ServerConfig, info ClientInfo) (*Client, error) {
	v, secret, err := prepareRemoteConfig(sc)
	if err != nil {
		return nil, err
	}
	transport, err := newHTTPTransport(v, secret)
	if err != nil {
		return nil, err
	}
	c := &Client{name: sc.Name, remote: transport, callTimeout: v.Timeout()}
	initCtx, cancel := context.WithTimeout(ctx, v.Timeout())
	defer cancel()
	if err := c.remoteHandshake(initCtx, info); err != nil {
		transport.abort()
		return nil, err
	}
	return c, nil
}

// RemoteOrigin is empty for process-backed clients.
func (c *Client) RemoteOrigin() string {
	if c == nil || c.remote == nil {
		return ""
	}
	return c.remote.bound.validated.TargetOrigin()
}

// The remote server controls metadata. Only expose locally constructed
// descriptions and a structural projection of each schema. In particular,
// instructions, serverInfo, annotations and titles are never sent to a model.
func (c *Client) remoteHandshake(ctx context.Context, info ClientInfo) error {
	t := c.remote
	raw, err := t.call(ctx, "initialize", map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    struct{}{},
		"clientInfo":      ServerInfo(info),
	})
	if err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	result := remoteObject(raw)
	caps, _ := result["capabilities"].(map[string]any)
	if _, ok := caps["tools"].(map[string]any); !ok || result["protocolVersion"] != ProtocolVersion {
		return errors.New("remote MCP requires the supported protocol version and tools capability")
	}
	// Extend the bound filter before publishing the client. Session IDs can
	// be opaque credentials too, including when echoed by a server.
	if session := t.sessionID(); session != "" {
		s := t.bound.sanitizer
		s.filter = redact.New(t.credential, session)
		s.redactionLookahead = s.filter.Lookahead()
	}
	if err := t.notify(ctx, "notifications/initialized", struct{}{}); err != nil {
		return fmt.Errorf("notifications/initialized: %w", err)
	}
	return c.remoteCatalog(ctx)
}

// Bound pagination as a single operation. A repeated cursor or a bad page
// invalidates the whole listing rather than publishing a partial catalog.
func (c *Client) remoteCatalog(ctx context.Context) error {
	const maxPages = 32
	remaining := c.remote.bound.validated.ResourceLimits().MaxResponseBytes
	args := map[string]string{}
	seen := map[string]bool{}
	aliases := map[string]bool{}
	for range maxPages {
		raw, err := c.remote.call(ctx, "tools/list", args)
		if err != nil {
			return fmt.Errorf("tools/list: %w", err)
		}
		remaining -= int64(len(raw))
		if remaining < 0 {
			return errRemoteLimit
		}
		page := remoteObject(raw)
		rows, ok := page["tools"].([]any)
		if !ok || len(rows)+len(c.tools) > 1024 {
			return errRemoteCatalog
		}
		for _, row := range rows {
			if err := ctx.Err(); err != nil {
				return err
			}
			tool, err := remoteTool(c.remote.bound, row)
			if err != nil {
				return err
			}
			alias := ToolAlias(c.name, tool.Name)
			if aliases[alias] {
				return errRemoteAlias
			}
			aliases[alias] = true
			c.tools = append(c.tools, tool)
		}
		next, present := page["nextCursor"]
		if !present {
			return nil
		}
		cursor, ok := next.(string)
		if !ok || cursor == "" || len(cursor) > 4096 || seen[cursor] {
			return errRemoteCatalog
		}
		seen[cursor] = true
		args["cursor"] = cursor
	}
	return errRemoteLimit
}

var errRemoteAlias = errors.New("remote MCP tool alias collision")

type remoteToolIdentity struct {
	server, origin, name string
}

// reserveRemoteAliases runs under the manager lock. Reconnect cannot
// transfer an exact-tool grant to another function that sanitizes to the
// same alias, even if the old tool temporarily disappears.
func (m *Manager) reserveRemoteAliases(c *Client) error {
	if c == nil || c.remote == nil {
		return nil
	}
	next := make(map[string]remoteToolIdentity, len(c.tools))
	for _, tool := range c.tools {
		key := ToolAlias(c.name, tool.Name)
		id := remoteToolIdentity{c.name, c.RemoteOrigin(), tool.Name}
		if old, exists := m.remoteAliases[key]; exists && old != id {
			return errRemoteAlias
		}
		next[key] = id
	}
	for key, id := range next {
		m.remoteAliases[key] = id
	}
	return nil
}

func (c *Client) closeRemote(timeout time.Duration) error {
	if !c.IsAlive() {
		return nil
	}
	c.markDead(ErrServerExited)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return c.remote.close(ctx)
}

// Never recreate an expired or failed session on the model's behalf.
func (c *Client) remoteFailure(err error) error {
	c.markDead(err)
	c.remote.abort()
	return err
}

func (c *Client) callRemote(ctx context.Context, name string, args json.RawMessage) (tools.ToolResult, error) {
	if !c.IsAlive() {
		return tools.ToolResult{}, ErrServerExited
	}
	if err := ctx.Err(); err != nil {
		return tools.ToolResult{}, err
	}
	found := false
	for _, tool := range c.tools {
		if name == tool.Name {
			found = true
			break
		}
	}
	if !found {
		return tools.ToolResult{}, errors.New("unknown remote MCP tool")
	}
	args = bytes.TrimSpace(args)
	if len(args) == 0 || bytes.Equal(args, []byte("null")) {
		args = json.RawMessage("{}")
	}
	if remoteObject(args) == nil {
		return tools.ToolResult{}, errors.New("invalid remote MCP tool arguments")
	}
	raw, err := c.remote.call(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		if errors.Is(err, errRemoteRPC) {
			return tools.ToolResult{}, err
		}
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			err = ErrToolCallTimeout
		}
		return tools.ToolResult{}, c.remoteFailure(err)
	}
	body, failed, err := remoteContent(raw)
	if err != nil {
		return tools.ToolResult{}, c.remoteFailure(err)
	}
	// Limit display processing before allocation. Keep the exact-match
	// lookahead plus a complete extra rune for the truncation marker.
	// Replace controls instead of executing terminal edits on sensitive data.
	s := c.remote.bound.sanitizer
	body = truncateValidUTF8(body, s.maxBytes+s.redactionLookahead+utf8.UTFMax)
	body = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return utf8.RuneError
		}
		return r
	}, body)
	body = strings.ReplaceAll(body, "[BEGIN UNTRUSTED REMOTE MCP OUTPUT", "(BEGIN UNTRUSTED REMOTE MCP OUTPUT")
	body = strings.ReplaceAll(body, "[END UNTRUSTED REMOTE MCP OUTPUT]", "(END UNTRUSTED REMOTE MCP OUTPUT)")
	return c.remote.bound.ToolResult(body, failed), nil
}
