package agent

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/tools"
)

type recordingLanguageTool struct {
	*recordingTool
	enabled bool
}

func (r *recordingLanguageTool) Automatic(path string) bool { return r.enabled && path == "source.py" }

func TestAutomaticLanguageDiagnostics(t *testing.T) {
	root := t.TempDir()
	edit := tools.NewWriteFileTool(root, nil)
	patch := tools.NewPatchFileTool(root, nil)
	args := json.RawMessage(`{"path":"source.py","content":"do not forward this body"}`)
	allow := permissions.DefaultPolicy().WithRule("lsp_diagnostics", permissions.DecisionAllow)
	lang := &recordingLanguageTool{
		recordingTool: &recordingTool{name: "lsp_diagnostics", approval: true, result: tools.ToolResult{
			Content: "file.py:1:2 bad type", Metadata: map[string]any{"diagnostic_count": 1},
		}},
	}
	a, _, _ := newAgentRig(t, &scriptedProvider{slug: "fixture"}, lang)
	before := tools.ToolResult{Content: "wrote file"}
	res := before
	a.SetPolicy(allow)
	a.appendLanguageDiagnostics(t.Context(), edit, args, &res)
	lang.enabled = true
	for _, policy := range []*permissions.Policy{
		permissions.DefaultPolicy(), allow.WithProfile(permissions.ProfileSafe),
		allow.WithRule("lsp_diagnostics", permissions.DecisionDeny),
	} {
		a.SetPolicy(policy)
		a.appendLanguageDiagnostics(t.Context(), edit, args, &res)
	}
	a.SetPolicy(allow)
	edit.DiagnosticsDisabled = true
	a.appendLanguageDiagnostics(t.Context(), edit, args, &res)
	require.Zero(t, lang.executed)
	require.Equal(t, before, res)
	edit.DiagnosticsDisabled = false
	a.appendLanguageDiagnostics(t.Context(), edit, args, &res)
	require.Equal(t, int32(1), lang.executed)
	require.JSONEq(t, `{"path":"source.py","max_results":10}`, lang.lastInput)
	require.Equal(t, "wrote file\n\nfile.py:1:2 bad type", res.Content)
	require.Equal(t, 1, res.Metadata["lsp_diagnostics"])
	require.False(t, res.IsError)
	res = tools.ToolResult{Content: "Applied 1 patch.\n\n--- a\n+++ b"}
	a.appendLanguageDiagnostics(t.Context(), patch, args, &res)
	require.Equal(t, "Applied 1 patch.\n\nfile.py:1:2 bad type\n\n--- a\n+++ b", res.Content)
	lang.result = tools.ToolResult{IsError: true, Content: "server failed"}
	res = before
	a.appendLanguageDiagnostics(t.Context(), edit, args, &res)
	require.Equal(t, before, res)
}
