package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/tools"
)

const (
	resourceList        = "resources/list"
	resourceRead        = "resources/read"
	resourceResultLimit = 16 << 10
	resourceWireLimit   = 256 << 10
	resourceCountLimit  = 128
)

// These adapters use local descriptions and schemas. No URI or server prose
// enters the tool catalog. The unexported discriminator cannot be set on wire.
func (c *Client) addResourceTools() error {
	if c.remote != nil {
		return errors.New("resources require stdio")
	}
	adapters := []ServerTool{
		{Name: "packetcode_list_resources", resource: resourceList, Description: "List this server's untrusted resources. Returns URIs and names.", InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)},
		{Name: "packetcode_read_resource", resource: resourceRead, Description: "Read untrusted text for one URI listed by this server. No binary data.", InputSchema: json.RawMessage(`{"type":"object","properties":{"uri":{"type":"string"}},"required":["uri"],"additionalProperties":false}`)},
	}
	for _, t := range c.tools {
		for _, adapter := range adapters {
			if ToolAlias(c.name, t.Name) == ToolAlias(c.name, adapter.Name) {
				return errors.New("MCP resource alias collision")
			}
		}
	}
	c.tools = append(c.tools, adapters...)
	return nil
}

type resourceEntry struct {
	URI  string `json:"uri"`
	Name string `json:"name"`
}

// A read must match a fresh complete listing, including any cursor pages.
// URIs are opaque server identifiers. PacketCode never opens them itself.
func (c *Client) listResources(ctx context.Context) ([]resourceEntry, error) {
	var entries []resourceEntry
	params := map[string]string{}
	seen := map[string]bool{}
	remaining := resourceWireLimit
	for range maxCatalogPages {
		raw, err := c.callTimed(ctx, resourceList, params)
		if err != nil {
			return nil, err
		}
		remaining -= len(raw)
		if remaining < 0 {
			return nil, errors.New("resource list exceeds byte limit")
		}
		var page struct {
			Resources  []resourceEntry `json:"resources"`
			NextCursor json.RawMessage `json:"nextCursor"`
		}
		if json.Unmarshal(raw, &page) != nil || page.Resources == nil || len(entries)+len(page.Resources) > resourceCountLimit {
			return nil, errors.New("invalid or oversized resource list")
		}
		for _, r := range page.Resources {
			if !validResourceURI(r.URI) || strings.TrimSpace(r.Name) == "" {
				return nil, errors.New("invalid resource")
			}
		}
		entries = append(entries, page.Resources...)
		if page.NextCursor == nil {
			return entries, nil
		}
		var next string
		if json.Unmarshal(page.NextCursor, &next) != nil || next == "" || len(next) > maxCursorBytes || seen[next] {
			return nil, errors.New("invalid resource cursor")
		}
		seen[next] = true
		params["cursor"] = next
	}
	return nil, errors.New("resource page limit exceeded")
}

func validResourceURI(uri string) bool {
	if len(uri) == 0 || len(uri) > 4096 || strings.ContainsFunc(uri, unicode.IsControl) {
		return false
	}
	u, err := url.Parse(uri)
	return err == nil && u.IsAbs() && u.User == nil
}

func (c *Client) resourceText(ctx context.Context, method string, params json.RawMessage) (string, error) {
	if c.remote != nil {
		return "", errors.New("resources require stdio")
	}
	var args map[string]string
	if json.Unmarshal(params, &args) != nil || args == nil || (method == resourceList && len(args) > 0) ||
		(method == resourceRead && (len(args) != 1 || !validResourceURI(args["uri"]))) {
		return "", errors.New("invalid resource arguments")
	}
	entries, err := c.listResources(ctx)
	if err != nil {
		return "", err
	}
	var text strings.Builder
	if method == resourceList {
		for _, e := range entries {
			fmt.Fprintf(&text, "%s  %s\n", e.URI, e.Name)
		}
		if len(entries) == 0 {
			return "No resources.", nil
		}
		return text.String(), nil
	}
	found := false
	for _, e := range entries {
		if e.URI == args["uri"] {
			found = true
			break
		}
	}
	if !found {
		return "", errors.New("resource not listed")
	}
	raw, err := c.callTimed(ctx, resourceRead, args)
	if err != nil {
		return "", err
	}
	var body struct {
		Contents []struct {
			URI  string          `json:"uri"`
			Text *string         `json:"text"`
			Blob json.RawMessage `json:"blob"`
		} `json:"contents"`
	}
	if len(raw) > resourceWireLimit || json.Unmarshal(raw, &body) != nil || len(body.Contents) == 0 || len(body.Contents) > resourceCountLimit {
		return "", errors.New("invalid or oversized resource response")
	}
	for _, item := range body.Contents {
		if item.URI != args["uri"] || item.Text == nil || item.Blob != nil {
			return "", errors.New("expected matching text resource")
		}
		text.WriteString(*item.Text)
	}
	return text.String(), nil
}

func (t *McpTool) executeResource(ctx context.Context, args json.RawMessage) (tools.ToolResult, error) {
	c := t.client
	timeout := c.callTimeout
	if timeout <= 0 {
		timeout = defaultInitTimeoutSec * time.Second
	}
	call, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	text, err := c.resourceText(call, t.resource, args)
	if ctx.Err() != nil {
		return tools.ToolResult{}, ctx.Err()
	}
	if errors.Is(call.Err(), context.DeadlineExceeded) {
		c.timedOut.Store(true)
		return tools.ToolResult{Content: "MCP resource timeout. Check /mcp status " + t.serverName, IsError: true}, nil
	}
	if err != nil {
		// Do not return server errors, URIs or opaque cursors as local diagnostics.
		if !c.IsAlive() {
			return t.exited(), nil
		}
		return tools.ToolResult{Content: "MCP resource unavailable. Check the listing, URI and response limits.", IsError: true}, nil
	}
	c.timedOut.Store(false)
	return resourceResult(c.resourceFilter, text), nil
}

func resourceResult(filter *redact.Filter, body string) tools.ToolResult {
	const begin = "[BEGIN UNTRUSTED MCP RESOURCE]\n"
	const end = "\n[END UNTRUSTED MCP RESOURCE]"
	const clipped = "\n[truncated]"
	body = filter.Text(body)
	body = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' || unicode.Is(unicode.Cf, r) {
			return '�'
		}
		return r
	}, body)
	body = strings.ReplaceAll(body, "[BEGIN UNTRUSTED MCP RESOURCE", "(BEGIN UNTRUSTED MCP RESOURCE")
	body = strings.ReplaceAll(body, "[END UNTRUSTED MCP RESOURCE", "(END UNTRUSTED MCP RESOURCE")
	if maxBytes := resourceResultLimit - len(begin) - len(end); len(body) > maxBytes {
		body = truncateValidUTF8(body, maxBytes-len(clipped)) + clipped
	}
	return tools.ToolResult{Content: begin + body + end, Metadata: map[string]any{"provenance": "untrusted-mcp-resource"}}
}
