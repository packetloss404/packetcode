package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Both transports bound the number of round trips and opaque cursor size.
const (
	maxCatalogPages = 32
	maxCursorBytes  = 4096
)

// stdioCatalog shares one deadline and the existing stdio message budget
// across pages. Only publish the catalog after the last page succeeds.
func (c *Client) stdioCatalog(ctx context.Context) error {
	params := map[string]string{}
	seen := make(map[string]bool)
	index := make(map[string]int)
	var tools []ServerTool
	remaining := scannerMaxBuf
	for range maxCatalogPages {
		raw, err := c.callTimed(ctx, "tools/list", params)
		if err != nil {
			return fmt.Errorf("tools/list: %w", err)
		}
		remaining -= len(raw)
		if remaining < 0 {
			return fmt.Errorf("tools/list: catalog exceeds %d bytes", scannerMaxBuf)
		}
		var page toolsListResult
		if err := json.Unmarshal(raw, &page); err != nil {
			return fmt.Errorf("decode tools/list result: %w", err)
		}
		if page.Tools == nil {
			return errors.New("tools/list: expected a tools array")
		}
		for _, tool := range page.Tools {
			if strings.TrimSpace(tool.Name) == "" {
				return errors.New("tools/list: missing tool name")
			}
			if i, exists := index[tool.Name]; exists {
				previous := tools[i]
				if tool.Description != previous.Description || !slices.Equal(tool.InputSchema, previous.InputSchema) {
					return errors.New("tools/list: conflicting definitions for the same tool name")
				}
				continue
			}
			index[tool.Name] = len(tools)
			tools = append(tools, tool)
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("tools/list: %w", err)
		}
		if page.NextCursor == nil {
			c.tools = tools
			return nil
		}
		var cursor string
		if err := json.Unmarshal(page.NextCursor, &cursor); err != nil || cursor == "" || len(cursor) > maxCursorBytes {
			return errors.New("tools/list: invalid nextCursor")
		}
		if seen[cursor] {
			return errors.New("tools/list: repeated nextCursor")
		}
		seen[cursor] = true
		params["cursor"] = cursor
	}
	return fmt.Errorf("tools/list: page limit of %d exceeded", maxCatalogPages)
}
