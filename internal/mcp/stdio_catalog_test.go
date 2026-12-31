package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/tools"
)

func TestStdioToolPages(t *testing.T) {
	const token = "  next+/=  "
	first := ServerTool{Name: "one", Description: "first", InputSchema: json.RawMessage(`{"type":"object"}`)}
	last := ServerTool{Name: "two", Description: "last", InputSchema: json.RawMessage(`{"type":"object"}`)}
	var calls atomic.Int32
	stub := makeBasicStub(t, "paged", nil, map[string]StubHandler{
		"tools/list": func(raw json.RawMessage) (any, *ErrorObj) {
			switch calls.Add(1) {
			case 1:
				assert.JSONEq(t, "{}", string(raw))
				return map[string]any{"tools": []ServerTool{first}, "nextCursor": token}, nil
			case 2:
				assert.JSONEq(t, `{"cursor":"  next+/=  "}`, string(raw))
				return map[string]any{"tools": []ServerTool{}, "nextCursor": "end"}, nil
			default:
				assert.JSONEq(t, `{"cursor":"end"}`, string(raw))
				return map[string]any{"tools": []ServerTool{first, last}}, nil
			}
		},
	})
	defer stub.Stop()
	c, err := NewClientWithStub("paged", stub, stubInfo, 5)
	require.NoError(t, err)
	defer c.Close(time.Second)
	require.Equal(t, []ServerTool{first, last}, c.Tools())
	require.EqualValues(t, 3, calls.Load())
	reg := tools.NewRegistry()
	reports := RegisterTools(reg, []*Client{c})
	require.Len(t, reports, 2)
	for _, name := range []string{"one", "two"} {
		_, ok := reg.Get("paged__" + name)
		require.True(t, ok)
	}
}

func TestStdioToolPagesRejectIncompleteCatalog(t *testing.T) {
	for _, tc := range []struct {
		name string
		next any
		want string
	}{
		{"repeated", "private-token", "repeated"},
		{"empty", "", "nextCursor"},
		{"null", nil, "nextCursor"},
		{"wrong type", 42, "nextCursor"},
		{"long", strings.Repeat("x", 4097), "nextCursor"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			stub := makeBasicStub(t, "bad", nil, map[string]StubHandler{
				"tools/list": func(json.RawMessage) (any, *ErrorObj) {
					if calls.Add(1) > 2 {
						return nil, &ErrorObj{Code: -1, Message: "unexpected extra request"}
					}
					return map[string]any{"tools": []ServerTool{{Name: "partial"}}, "nextCursor": tc.next}, nil
				},
			})
			defer stub.Stop()
			c, err := NewClientWithStub("bad", stub, stubInfo, 5)
			require.ErrorContains(t, err, tc.want)
			require.NotContains(t, err.Error(), "private-token")
			require.Nil(t, c)
		})
	}
}

func TestStdioToolPageLimit(t *testing.T) {
	var calls atomic.Int32
	stub := makeBasicStub(t, "endless", nil, map[string]StubHandler{
		"tools/list": func(json.RawMessage) (any, *ErrorObj) {
			page := calls.Add(1)
			if page > 32 {
				return nil, &ErrorObj{Code: -1, Message: "unexpected extra request"}
			}
			return map[string]any{"tools": []ServerTool{}, "nextCursor": fmt.Sprint(page)}, nil
		},
	})
	defer stub.Stop()
	c, err := NewClientWithStub("endless", stub, stubInfo, 5)
	require.ErrorContains(t, err, "page limit")
	require.Nil(t, c)
	require.EqualValues(t, 32, calls.Load())
}

func TestStdioToolPagesShareByteLimit(t *testing.T) {
	// Each response fits in a single frame, but together they exceed the
	// catalog budget. Count the whole result, including server metadata.
	padding := strings.Repeat("a", scannerMaxBuf/2)
	stub := makeBasicStub(t, "large", nil, map[string]StubHandler{
		"tools/list": func(raw json.RawMessage) (any, *ErrorObj) {
			page := map[string]any{"tools": []ServerTool{}, "_meta": map[string]string{"data": padding}}
			if string(raw) == "{}" {
				page["nextCursor"] = "last"
			}
			return page, nil
		},
	})
	defer stub.Stop()
	c, err := NewClientWithStub("large", stub, stubInfo, 10)
	require.ErrorContains(t, err, "catalog exceeds")
	require.Nil(t, c)
}

func TestStdioToolPagesFailTogether(t *testing.T) {
	for _, tc := range []struct {
		name string
		page any
		want string
	}{
		{"missing tools", map[string]any{}, "tools array"},
		{"malformed", map[string]any{"tools": 3}, "decode tools/list"},
		{"null entry", map[string]any{"tools": []any{nil}}, "tool name"},
		{"conflict", map[string]any{"tools": []ServerTool{{Name: "first", Description: "changed"}}}, "conflicting"},
		{"RPC error", nil, "fixture failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := makeBasicStub(t, "partial", nil, map[string]StubHandler{
				"tools/list": func(raw json.RawMessage) (any, *ErrorObj) {
					if string(raw) == "{}" {
						return map[string]any{"tools": []ServerTool{{Name: "first"}}, "nextCursor": "more"}, nil
					}
					if tc.page == nil {
						return nil, &ErrorObj{Code: -1, Message: "fixture failed"}
					}
					return tc.page, nil
				},
			})
			defer stub.Stop()
			c, err := NewClientWithStub("partial", stub, stubInfo, 5)
			require.ErrorContains(t, err, tc.want)
			require.Nil(t, c)
		})
	}
}

func TestStdioCancelDuringSecondPage(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stub := makeBasicStub(t, "paged", nil, map[string]StubHandler{
		"tools/list": func(raw json.RawMessage) (any, *ErrorObj) {
			if string(raw) == "{}" {
				return map[string]any{"tools": []ServerTool{{Name: "first"}}, "nextCursor": "more"}, nil
			}
			cancel()
			return map[string]any{"tools": []ServerTool{{Name: "last"}}}, nil
		},
	})
	stub.Start()
	defer stub.Stop()
	timeout := testwait.Timeout(time.Second)
	c, err := newClientFromIO(ctx, "paged", stub.StdinWriter(), stub.StdoutReader(), nil, nil, timeout, timeout, stubInfo)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, c)
}
