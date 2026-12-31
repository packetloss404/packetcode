package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/hooks"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
)

func TestPreToolUseChecksApprovalEdits(t *testing.T) {
	// Record the real hook payloads. A recording tool counts dispatches
	// without running the proposed or edited command.
	check := `payload=$(cat)
printf '%s\n' "$payload" >> checks.jsonl
case "$payload" in *'"command":"echo blocked"'*) echo 'blocked by fixture' >&2; exit 7;; esac`
	if runtime.GOOS == "windows" {
		check = `$payload = [Console]::In.ReadToEnd()
[IO.File]::AppendAllText('checks.jsonl', $payload + [Environment]::NewLine)
if (($payload | ConvertFrom-Json).arguments.command -eq 'echo blocked') { 'blocked by fixture'; exit 7 }`
	}
	const (
		original = `{"command":"echo original"}`
		allowed  = `{"command":"echo allowed"}`
		blocked  = `{"command":"echo blocked"}`
		denied   = `{"command":"echo denied"}`
	)
	for _, tc := range []struct {
		name, proposed, approved string
		checked                  []string
		rejection                string
	}{
		{"hook blocks edit", original, blocked, []string{original, blocked}, "blocked by fixture"},
		{"allowed edit", original, allowed, []string{original, allowed}, ""},
		{"echoed approval", original, original, []string{original}, ""},
		{"approval without edits", original, "", []string{original}, ""},
		{"policy blocks edit before hook", original, denied, []string{original}, "permission denied after approval edit"},
		{"hook blocks proposal before approval", blocked, allowed, []string{blocked}, "blocked by fixture"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tool := &recordingTool{name: "execute_command", approval: true}
			a, sm, _ := newAgentRig(t, &scriptedProvider{}, tool)
			a.SetApprover(rewritingApprover{params: tc.approved})
			a.SetPolicy(permissions.Must(config.PermissionConfig{Rules: []config.PermissionRule{
				{Tool: tool.name, Action: "deny", Command: "echo denied"},
			}}))
			a.hooks = hooks.New(config.HooksConfig{
				PreToolUse:  []config.HookConfig{{Matcher: tool.name, Command: check}},
				PostToolUse: []config.HookConfig{{Matcher: tool.name, Command: touchCommand("ran-post-hook")}},
			}, dir)
			call := provider.ToolCall{ID: "call-1", Name: tool.name, Arguments: tc.proposed}
			events := make(chan AgentEvent, 10)
			got, err := a.handleToolCall(t.Context(), call, events, nil, tools.MCPExposure{})
			require.NoError(t, err)
			close(events)
			final := tc.proposed
			if tc.proposed != blocked && tc.approved != "" {
				final = tc.approved
			}
			require.Equal(t, final, got.arguments)
			var eventTypes []EventType
			for ev := range events {
				eventTypes = append(eventTypes, ev.Type)
				if ev.Type == EventToolCallProposed || ev.Type == EventToolApprovalRequested {
					require.Equal(t, tc.proposed, ev.ToolCall.Arguments)
				} else {
					require.Equal(t, final, ev.ToolCall.Arguments)
				}
			}
			wantEvents := []EventType{EventToolCallProposed}
			if tc.proposed != blocked {
				wantEvents = append(wantEvents, EventToolApprovalRequested)
			}
			if tc.rejection != "" {
				require.Zero(t, tool.executed)
				require.NoFileExists(t, filepath.Join(dir, "ran-post-hook"))
				require.Equal(t, append(wantEvents, EventToolCallRejected), eventTypes)
				require.True(t, got.failed)
				require.Contains(t, got.content, tc.rejection)
				msgs := sm.Current().Messages
				require.Len(t, msgs, 1)
				require.Equal(t, provider.RoleTool, msgs[0].Role)
				require.Equal(t, call.ID, msgs[0].ToolCallID)
				require.Equal(t, got.content, msgs[0].Content)
			} else {
				require.EqualValues(t, 1, tool.executed)
				require.Equal(t, final, tool.lastInput)
				require.FileExists(t, filepath.Join(dir, "ran-post-hook"))
				require.Equal(t, append(wantEvents, EventToolCallApproved, EventToolCallExecuted), eventTypes)
			}
			data, err := os.ReadFile(filepath.Join(dir, "checks.jsonl"))
			require.NoError(t, err)
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			require.Len(t, lines, len(tc.checked))
			for i, want := range tc.checked {
				var payload hooks.ToolPayload
				require.NoError(t, json.Unmarshal([]byte(lines[i]), &payload))
				require.Equal(t, call.ID, payload.ToolCallID)
				require.JSONEq(t, want, string(payload.Arguments))
			}
		})
	}
}
