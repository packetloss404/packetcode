package agent

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/packetcode/packetcode/internal/computers"
	"github.com/packetcode/packetcode/internal/hooks"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/tools"
)

// An optional check after a successful local edit must never turn the edit
// into a failure. An approval for a write does not grant permission to start
// another program. If the server needs its own prompt, use the explicit tool.
func (a *Agent) appendLanguageDiagnostics(ctx context.Context, tool tools.Tool, params json.RawMessage, res *tools.ToolResult) {
	if res.IsError || ctx.Err() != nil {
		return
	}
	switch edit := tool.(type) {
	case *tools.WriteFileTool:
		if edit.DiagnosticsDisabled || edit.Backend == nil || edit.Backend.Kind() != computers.KindLocal {
			return
		}
	case *tools.PatchFileTool:
		if edit.DiagnosticsDisabled || edit.Backend == nil || edit.Backend.Kind() != computers.KindLocal {
			return
		}
	default:
		return
	}
	var edit struct{ Path string }
	if json.Unmarshal(params, &edit) != nil || edit.Path == "" {
		return
	}
	registered, _ := a.toolRegistry.Get("lsp_diagnostics")
	language, ok := registered.(interface {
		tools.Tool
		Automatic(path string) bool
	})
	if !ok || !language.Automatic(edit.Path) {
		return
	}
	args, err := json.Marshal(map[string]any{"path": edit.Path, "max_results": 10})
	if err != nil {
		return
	}
	req := permissions.Request{ToolName: language.Name(), RequiresApproval: true, Params: args}
	if a.currentPolicy().Decide(req).Decision != permissions.DecisionAllow {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := a.hooks.RunPreToolUse(ctx, hooks.ToolPayload{
		SessionID: a.currentSessionID(), ToolName: language.Name(), Arguments: args,
	}); err != nil || a.currentPolicy().Decide(req).Decision != permissions.DecisionAllow {
		return
	}
	report, err := language.Execute(ctx, args)
	if err != nil || report.IsError {
		return
	}
	count, _ := report.Metadata["diagnostic_count"].(int)
	if count == 0 {
		return
	}
	if res.Metadata == nil {
		res.Metadata = map[string]any{}
	}
	res.Metadata["lsp_diagnostics"] = count
	// Keep the unified patch intact for the diff preview.
	before, diff, found := strings.Cut(res.Content, "\n--- ")
	res.Content = strings.TrimRight(before, "\n") + "\n\n" + report.Content
	if found {
		res.Content += "\n\n--- " + diff
	}
}
