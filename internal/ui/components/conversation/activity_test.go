package conversation

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/tools"
)

func TestConciseViewKeepsAnswersAndHidesReasoning(t *testing.T) {
	m := New()
	m.Resize(84, 24)
	m.AppendAgentReasoning("model", "codex", "reasoning before answer")
	require.True(t, m.IsEmpty())
	m.AppendAgentText("model", "codex", "Review findings\n")
	m.AppendAgentReasoning("model", "codex", "interleaved reasoning")
	m.AppendAgentText("model", "codex", "main.go:23 needs a nil check.")
	live := stripANSI(m.PendingView())
	require.NotContains(t, live, "reasoning")
	require.Contains(t, live, "Review findings")
	require.Contains(t, live, "main.go:23 needs a nil check.")
	m.FinaliseAgent()
	require.Equal(t, live+"\n", stripANSI(strings.Join(m.DrainEmits(), "")))
	require.Empty(t, m.PendingView())
}

func TestExplorationWaitsForBoundaryAndKeepsReview(t *testing.T) {
	m := New()
	m.Resize(88, 24)
	for _, name := range []string{"read_file", "search_codebase", "list_directory", "read_file", "find_references"} {
		m.AppendAgentText("model", "codex", "pre-tool scaffolding")
		m.AppendToolCall(name, `{"path":"main.go","query":"TODO"}`)
		m.CompleteToolCall(name, tools.ToolResult{Content: "long raw output"})
		require.Empty(t, m.DrainEmits())
	}
	summary := "2 reads · 1 search · 1 directory listing · 1 symbol lookup"
	require.Contains(t, stripANSI(m.PendingView()), summary)
	m.AppendToolCall("patch_file", `{"path":"main.go"}`)
	m.CompleteToolCall("patch_file", tools.ToolResult{Content: "Applied\n--- main.go\n+++ main.go\n@@ -1 +1 @@\n-old\n+new\n"})
	m.AppendAgentText("model", "codex", "Updated the nil check.")
	m.FinaliseAgent()
	text := stripANSI(strings.Join(m.DrainEmits(), "\n"))
	require.Equal(t, 1, strings.Count(text, summary))
	require.NotContains(t, text, "long raw output")
	require.NotContains(t, text, "scaffolding")
	require.Contains(t, text, "Update(main.go)")
	require.Contains(t, text, "- old")
	require.Contains(t, text, "+ new")
	require.Contains(t, text, "Updated the nil check.")
	require.Less(t, strings.Index(text, summary), strings.Index(text, "Update(main.go)"))
	require.Empty(t, m.PendingView())
}

func TestExplorationShowsTruncationWithoutRawOutput(t *testing.T) {
	m := New()
	m.Resize(88, 24)
	for _, name := range []string{"search_codebase", "list_directory"} {
		m.AppendToolCall(name, "{}")
		m.CompleteToolCall(name, tools.ToolResult{Content: "private output", Metadata: map[string]any{"truncated": true}})
	}
	text := stripANSI(m.PendingView())
	require.Contains(t, text, "1 search · 1 directory listing · 2 truncated")
	require.NotContains(t, text, "private output")
}

func TestExplorationPreservesProblemsAndHooks(t *testing.T) {
	m := New()
	m.Resize(90, 24)
	m.AppendToolCall("read_file", `{"path":"ok.go"}`)
	m.CompleteToolCall("read_file", tools.ToolResult{Content: "source"})
	m.AppendToolCall("read_file", `{"path":"bad.go"}`)
	m.CompleteToolCall("read_file", tools.ToolResult{Content: "permission denied", IsError: true})
	m.AppendToolCall("list_directory", `{}`)
	m.CompleteToolCall("list_directory", tools.ToolResult{Content: "list\n[PostToolUse hook error]\ncheck failed"})
	m.AppendToolCall("get_diagnostics", `{}`)
	m.CompleteToolCall("get_diagnostics", tools.ToolResult{Content: "main.go:23 warning"})
	m.AppendToolCall("read_file", `{"path":"last.go"}`)
	m.CompleteToolCall("read_file", tools.ToolResult{Content: "source"})
	m.AppendError("provider stopped")
	m.FinaliseAgent()
	text := stripANSI(strings.Join(m.DrainEmits(), "\n"))
	for _, want := range []string{"Read(ok.go)", "permission denied", "check failed", "main.go:23 warning", "Read(last.go)", "provider stopped"} {
		require.Contains(t, text, want)
	}
	require.NotContains(t, text, "source")
	require.Less(t, strings.Index(text, "Read(last.go)"), strings.Index(text, "provider stopped"))
}

func TestDoctorSummaryAndVerboseMode(t *testing.T) {
	m := New()
	m.Resize(90, 24)
	result := tools.ToolResult{
		Content:  `{"schema_version":1,"status":"fail"}`,
		Metadata: map[string]any{"summary": "Startup settings · fail mcp.config"},
	}
	m.AppendToolCall("doctor", "{}")
	m.CompleteToolCall("doctor", result)
	text := stripANSI(strings.Join(m.DrainEmits(), "\n"))
	require.Contains(t, text, "Check PacketCode")
	require.Contains(t, text, "fail mcp.config")
	require.NotContains(t, text, "schema_version")
	m.SetVerbose(true)
	m.AppendToolCall("doctor", "{}")
	m.CompleteToolCall("doctor", result)
	require.Contains(t, strings.Join(m.DrainEmits(), ""), "schema_version")
}

func TestCommandPreviewAndVerboseMode(t *testing.T) {
	long := "first\ncontext\nhidden line\nmore\nmore\nlast test\nPASS\n[exit 0]"
	m := New()
	m.Resize(90, 24)
	m.AppendToolCallWithID("execute_command", `{"command":"go test"}`, "t")
	m.AppendToolOutput("t", "earlier\none\ntwo\nprogress\n")
	live := stripANSI(m.PendingView())
	require.Contains(t, live, "progress")
	require.NotContains(t, live, "earlier")
	m.CompleteToolCall("execute_command", tools.ToolResult{Content: long})
	text := stripANSI(strings.Join(m.DrainEmits(), "\n"))
	require.NotContains(t, text, "hidden line")
	require.NotContains(t, text, "progress")
	for _, want := range []string{"first", "3 lines hidden", "/transcript", "PASS", "[exit 0]"} {
		require.Contains(t, text, want)
	}
	m.AppendToolCall("execute_command", `{"command":"go test"}`)
	m.CompleteToolCall("execute_command", tools.ToolResult{Content: long, IsError: true})
	require.Contains(t, strings.Join(m.DrainEmits(), ""), "hidden line")
	m.SetVerbose(true)
	m.AppendToolCall("execute_command", `{"command":"go test"}`)
	m.CompleteToolCall("execute_command", tools.ToolResult{Content: long})
	require.Contains(t, strings.Join(m.DrainEmits(), ""), "hidden line")
	m.AppendAgentReasoning("model", "codex", "detail")
	require.Contains(t, m.PendingView(), "detail")
	m.SetVerbose(false)
	require.Empty(t, m.PendingView())
	m.FinaliseAgent()
	require.Empty(t, m.DrainEmits())
}

func TestRecordedInspectionPreservesUnknownOutcome(t *testing.T) {
	m := New()
	m.AppendRecordedTool("read_file", `{"path":"main.go"}`, "permission denied")
	require.Contains(t, m.View(), "permission denied")
	m.AppendRecordedTool("search_codebase", `{}`, strings.Repeat("result\n", 40))
	require.Contains(t, m.View(), "/transcript")
}
