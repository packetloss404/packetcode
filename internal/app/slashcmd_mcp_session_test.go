package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/mcp"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

type mcpMenuTool struct {
	approverTestTool
	alias, description string
}

func (t mcpMenuTool) Name() string        { return t.alias }
func (t mcpMenuTool) ServerName() string  { return "local" }
func (t mcpMenuTool) Description() string { return t.description }

func (a *App) submitMCP(t *testing.T, tail string) {
	t.Helper()
	_, cmd := a.updateInner(input.SubmitMsg{Text: "/mcp " + tail})
	require.Nil(t, cmd, "MCP selection should be local and synchronous")
}

func toolNames(defs []provider.ToolDefinition) []string {
	var names []string
	for _, d := range defs {
		names = append(names, d.Name)
	}
	return names
}

func TestMCPMenuSelectionAndBudget(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	a.mcp = mcp.NewManager(mcp.Config{})
	reg := a.deps.Tools
	native := toolNames(a.activeToolDefinitions())
	reg.Register(mcpMenuTool{alias: "local__large", description: strings.Repeat("private-tool-description", 100)})
	reg.Register(mcpMenuTool{alias: "local__small", description: "short"})
	report := a.mcpSelection()
	require.Len(t, report.tools, 2)
	small := report.tools[1].Tokens
	before := r.sessions.Current()
	a.submitMCP(t, "")
	convContains(t, a, "2 of 2 tools included")
	a.submitMCP(t, "select")
	a.submitMCP(t, "budget")
	convContains(t, a, "budget off")
	convContains(t, a, fmt.Sprintf("local__small · ~%d · included", small))
	require.NotContains(t, convText(a), "private-tool-description")
	require.Equal(t, before, r.sessions.Current())

	// Skip a large first tool without starving a later exact fit.
	a.submitMCP(t, fmt.Sprintf("budget %d", small))
	convContains(t, a, fmt.Sprintf("1 of 2 tools included · ~%d schema tokens · budget %d", small, small))
	convContains(t, a, "over budget")
	require.ElementsMatch(t, append(native, "local__small"), toolNames(a.activeToolDefinitions()))
	a.submitMCP(t, "select local__large")
	require.Equal(t, session.MCPPolicy{Only: true, Names: []string{"local__large"}, Budget: small}, r.sessions.MCPPolicy())
	require.Equal(t, native, toolNames(a.activeToolDefinitions()))
	convContains(t, a, "not selected")
	a.submitMCP(t, "budget off")
	require.ElementsMatch(t, append(native, "local__large"), toolNames(a.activeToolDefinitions()))
	a.submitMCP(t, "select none")
	require.Equal(t, native, toolNames(a.activeToolDefinitions()))
	a.submitMCP(t, "select local__small local__large")
	require.Equal(t, []string{"local__large", "local__small"}, r.sessions.MCPPolicy().Names)
	a.submitMCP(t, "select all")
	require.Equal(t, session.MCPPolicy{}, r.sessions.MCPPolicy())
	require.Len(t, reg.All(), len(native)+2, "selection never unregisters tools")
	require.Contains(t, renderHelp(), "/mcp select")
	require.Contains(t, renderHelp(), "/mcp budget")
}

func TestMCPMenuRejectsBadInputsAtomically(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	a.deps.Tools.Register(mcpMenuTool{alias: "local__search"})
	a.deps.Tools.Register(mcpMenuTool{alias: "all"})
	a.submitMCP(t, "select -- all")
	require.Equal(t, []string{"all"}, r.sessions.MCPPolicy().Names)
	a.submitMCP(t, "budget 200")
	before := r.sessions.Current()
	for _, cmd := range []string{
		"select local__search write_file", "select local__search local__missing",
		"select none local__search", "select all local__search", "select local__search local__search",
		"select --", "select local__*", "select .", "select @private.txt", "select private-token-value",
		"budget 0", "budget -5", "budget 100000001", "budget 12.5", "budget 99999999999999999999",
		"budget 100 off", "budget off 100", "budget off extra", "budget +10",
	} {
		a.submitMCP(t, cmd)
		require.Equal(t, before, r.sessions.Current(), cmd)
	}
	require.NotContains(t, convText(a), "private-token-value")
	require.Empty(t, a.promptHistory)
	a.updateInner(input.SubmitMsg{Text: "/loop 10m /mcp select all"})
	require.Empty(t, a.loops)
	require.Equal(t, before, r.sessions.Current())
	a.streaming = true
	a.submitMCP(t, "select all")
	a.submitMCP(t, "budget off")
	convContains(t, a, "finish the current operation")
	require.Equal(t, before, r.sessions.Current())
	a.submitMCP(t, "budget")
	convContains(t, a, "budget 200")
}

func TestMCPMenuResumeAndReconnection(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	reg := a.deps.Tools
	reg.Register(mcpMenuTool{alias: "local__find", description: "initial"})
	a.handleNewCommand(nil)
	require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleUser, Content: "previous turn"}))
	chat := r.sessions.Current().ID
	a.submitMCP(t, "select local__find")
	a.submitMCP(t, "budget 500")
	a.handleNewCommand(nil)
	require.NotEqual(t, chat, r.sessions.Current().ID)
	require.Equal(t, session.MCPPolicy{}, r.sessions.MCPPolicy())
	reg.Unregister("local__find")
	reg.Register(mcpMenuTool{alias: "local__new"})
	a.handleResumeCommand([]string{chat})
	require.Equal(t, chat, r.sessions.Current().ID)
	a.submitMCP(t, "select")
	convContains(t, a, "local__find · selected, unavailable")
	require.NotContains(t, toolNames(a.activeToolDefinitions()), "local__new")
	reg.Register(mcpMenuTool{alias: "local__find", description: strings.Repeat("big", 2000)})
	a.submitMCP(t, "budget")
	convContains(t, a, "over budget")
	require.NotContains(t, toolNames(a.activeToolDefinitions()), "local__find")
	reg.Register(mcpMenuTool{alias: "local__find", description: "short"})
	require.Contains(t, toolNames(a.activeToolDefinitions()), "local__find")
	r.prov.supportsTools = false
	a.submitMCP(t, "select")
	convContains(t, a, "does not support tool calls")
	require.Empty(t, a.activeToolDefinitions())
	require.Equal(t, session.MCPPolicy{Only: true, Names: []string{"local__find"}, Budget: 500}, r.sessions.MCPPolicy())
}

func TestMCPMenuSaveFailureKeepsOldSelection(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	a.submitMCP(t, "select none")
	before := r.sessions.Current()
	dir := filepath.Join(r.tmp, "sessions")
	require.NoError(t, os.Rename(dir, dir+".saved"))
	require.NoError(t, os.WriteFile(dir, []byte("blocked"), 0600))
	a.submitMCP(t, "select all")
	convContains(t, a, "could not save")
	require.Equal(t, before, r.sessions.Current())
	a.deps.Sessions = session.NewManager(t.TempDir())
	a.submitMCP(t, "budget 100")
	convContains(t, a, "no session loaded")
}

func TestMCPMenuContextAndPreflightAgree(t *testing.T) {
	r, p := preflightRig(t)
	a := r.app
	a.deps.Tools.Register(mcpMenuTool{alias: "local__small"})
	a.deps.Tools.Register(mcpMenuTool{alias: "local__big", description: strings.Repeat("abc", 5000)})
	require.True(t, a.shouldAutoCompact("prompt"), "the new tool was absent from the previous receipt")
	a.submitMCP(t, "budget 200")
	require.False(t, a.shouldAutoCompact("prompt"))
	defs := a.activeToolDefinitions()
	require.Contains(t, toolNames(defs), "local__small")
	require.NotContains(t, toolNames(defs), "local__big")
	a.handleContext()
	est := a.contextMgr.EstimateProviderRequest(p, r.sessions.Current().Model, a.deps.SystemPrompt, r.sessions.Current().Messages, defs)
	convContains(t, a, fmt.Sprintf("tool schemas ~%d (%d tools)", est.ToolSchemas, len(defs)))
	convContains(t, a, "/mcp select for details")
	_, cmd := a.startTurn("prompt", true)
	reply := preflightReply(t, cmd)
	require.NotEmpty(t, p.counted)
	require.Equal(t, defs, (<-p.counted).Tools)
	a.submitMCP(t, "budget off")
	require.Equal(t, 200, r.sessions.MCPPolicy().Budget)
	_, cmd = a.Update(reply)
	newDrainPump(t, a, cmd).RunUntil(testwait.Timeout(time.Second), func() bool { return !a.streaming })
	require.Len(t, p.generated, 1)
	require.Equal(t, defs, (<-p.generated).Tools)
}

func TestMCPMenuReconnectInvalidatesPendingNativeCount(t *testing.T) {
	r, p := preflightRig(t)
	a := r.app
	a.deps.Tools.Register(mcpMenuTool{alias: "local__small"})
	_, cmd := a.startTurn("prompt", true)
	reply := preflightReply(t, cmd)
	reply.tokens = p.ctxWindow // this stale count would trigger a summary
	a.deps.Tools.Unregister("local__small")
	_, cmd = a.Update(reply)
	convContains(t, a, "Tool schemas changed during token counting")
	newDrainPump(t, a, cmd).RunUntil(testwait.Timeout(time.Second), func() bool { return !a.streaming })
	require.Len(t, p.generated, 1)
	require.NotContains(t, toolNames((<-p.generated).Tools), "local__small")
}

func TestMCPMenuCompactionUsesCurrentSelection(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	native := a.activeToolDefinitions()
	a.deps.Tools.Register(mcpMenuTool{alias: "local__big", description: strings.Repeat("schema", 2500)})
	a.submitMCP(t, "select none")
	for range 12 {
		require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleUser, Content: "history"}))
	}
	r.prov.turns = [][]provider.StreamEvent{{
		{Type: provider.EventTextDelta, TextDelta: "summary"},
		{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 80, OutputTokens: 10}},
	}}
	_, cmd := a.handleCompactCommand([]string{"--keep", "3"})
	newDrainPump(t, a, cmd).RunUntil(testwait.Timeout(time.Second), func() bool { return !a.streaming })
	cur := r.sessions.Current()
	require.True(t, cur.HasCompactionBackup())
	require.Equal(t, a.contextMgr.EstimateProviderRequest(r.prov, cur.Model, a.deps.SystemPrompt, cur.Messages, native).Total, cur.TokenUsage.ContextTokens)
	a.submitMCP(t, "select all")
	a.handleCompactCommand([]string{"--restore"})
	cur = r.sessions.Current()
	require.Len(t, cur.Messages, 12)
	require.Equal(t, a.contextMgr.EstimateProviderRequest(r.prov, cur.Model, a.deps.SystemPrompt, cur.Messages, a.activeToolDefinitions()).Total, cur.TokenUsage.ContextTokens)
	require.Contains(t, toolNames(a.activeToolDefinitions()), "local__big")
}
