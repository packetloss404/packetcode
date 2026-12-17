package statusline

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mattn/go-runewidth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/testwait"
)

// TestSnapshotClaudeCodeCompat verifies the emitted JSON carries both
// packetcode's native fields and the Claude Code-compatible aliases, so a
// statusline script written for Claude Code works unchanged.
func TestSnapshotClaudeCodeCompat(t *testing.T) {
	snap := Snapshot{
		WorkingDir:    "/home/me/proj",
		Model:         ModelInfo{ID: "gpt-5.6-sol"},
		ContextWindow: ContextInfo{Used: 12000, Max: 272000, UsedPercentage: 4},
	}
	raw, err := json.Marshal(snap)
	require.NoError(t, err)

	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))

	// Native fields still present.
	assert.Equal(t, "/home/me/proj", got["working_dir"])
	// Claude Code alias for the working directory.
	assert.Equal(t, "/home/me/proj", got["cwd"])

	// model.display_name falls back to the id.
	model := got["model"].(map[string]any)
	assert.Equal(t, "gpt-5.6-sol", model["id"])
	assert.Equal(t, "gpt-5.6-sol", model["display_name"])

	// context_window: native + Claude Code aliases.
	cw := got["context_window"].(map[string]any)
	assert.EqualValues(t, 4, cw["used_percentage"])
	assert.EqualValues(t, 272000, cw["context_window_size"])
	usage := cw["current_usage"].(map[string]any)
	assert.EqualValues(t, 12000, usage["input_tokens"])
	assert.EqualValues(t, 0, usage["cache_read_input_tokens"])
}

// TestContextInfoCacheSplitIsASubset pins the invariant that makes the
// Claude Code alias honest: current_usage's three fields are disjoint and
// must sum back to `used`, because packetcode's Used already contains the
// cache figures. A regression that emitted Used as input_tokens *and* the
// cache counts alongside it would inflate every summing script by the
// cached amount.
func TestContextInfoCacheSplitIsASubset(t *testing.T) {
	raw, err := json.Marshal(ContextInfo{
		Used:          12000,
		Max:           272000,
		CacheCreation: 1000,
		CacheRead:     9000,
	})
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))

	// Native fields report the subsets as reported.
	assert.EqualValues(t, 12000, got["used"])
	assert.EqualValues(t, 1000, got["cache_creation"])
	assert.EqualValues(t, 9000, got["cache_read"])

	usage := got["current_usage"].(map[string]any)
	assert.EqualValues(t, 2000, usage["input_tokens"], "input_tokens must be the uncached remainder")
	assert.EqualValues(t, 1000, usage["cache_creation_input_tokens"])
	assert.EqualValues(t, 9000, usage["cache_read_input_tokens"])

	sum := usage["input_tokens"].(float64) +
		usage["cache_creation_input_tokens"].(float64) +
		usage["cache_read_input_tokens"].(float64)
	assert.EqualValues(t, 12000, sum, "current_usage fields must sum to used")
}

// TestContextInfoCacheSplitNeverNegative guards the clamp: a provider that
// reports cache counts larger than its own prompt total must not make
// input_tokens go negative, which would break any script doing arithmetic.
func TestContextInfoCacheSplitNeverNegative(t *testing.T) {
	raw, err := json.Marshal(ContextInfo{Used: 100, CacheRead: 900})
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	usage := got["current_usage"].(map[string]any)
	assert.EqualValues(t, 0, usage["input_tokens"])
	assert.EqualValues(t, 900, usage["cache_read_input_tokens"])
}

// TestModelDisplayNameHonoured confirms an explicit display name wins over the id.
func TestModelDisplayNameHonoured(t *testing.T) {
	raw, err := json.Marshal(ModelInfo{ID: "gpt-5.6-sol", DisplayName: "GPT-5.6-Sol"})
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, "GPT-5.6-Sol", got["display_name"])
}

func TestRunner_RenderPassesJSONOnStdin(t *testing.T) {
	command := "read input; case \"$input\" in *gpt-test*) printf custom-status;; *) exit 1;; esac"
	if runtime.GOOS == "windows" {
		command = "$data = [Console]::In.ReadToEnd(); if ($data -match 'gpt-test') { 'custom-status' } else { exit 1 }"
	}
	// This spawns the same Windows PowerShell that internal/hooks does, so it
	// carries the same trap: the first one on a machine costs about 4.6s
	// against what used to be a five-second budget, and every later one costs
	// under 0.2s. Today internal/hooks runs earlier and absorbs that cost,
	// which is the only reason this test is not the flaky one -- a dependency
	// on package scheduling that nothing here states or enforces. See the
	// TestMain comment in internal/hooks for the measurements.
	r := New(config.StatusLineConfig{Command: command, TimeoutSec: testwait.Seconds(2 * time.Second)}, t.TempDir())
	require.NotNil(t, r)

	out, err := r.Render(context.Background(), Snapshot{
		Provider: ProviderInfo{Slug: "openai", DisplayName: "OpenAI"},
		Model:    ModelInfo{ID: "gpt-test"},
	})
	require.NoError(t, err)
	assert.Equal(t, "custom-status", out)
}

func TestNew_DisabledWithoutCommand(t *testing.T) {
	assert.Nil(t, New(config.StatusLineConfig{}, t.TempDir()))
}

func TestRunner_RenderTimeoutMessage(t *testing.T) {
	command := "sleep 5"
	if runtime.GOOS == "windows" {
		command = "Start-Sleep -Seconds 5"
	}
	r := New(config.StatusLineConfig{Command: command, TimeoutSec: 1}, t.TempDir())
	require.NotNil(t, r)

	start := time.Now()
	_, err := r.Render(context.Background(), Snapshot{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out after 1s")
	assert.Contains(t, err.Error(), "process tree cancellation requested")
	assert.Less(t, time.Since(start), 3*time.Second)
}

func TestRunner_RenderTruncatesStdout(t *testing.T) {
	command := "yes s | head -c 70000"
	if runtime.GOOS == "windows" {
		command = "$out = 's' * 70000; [Console]::Out.Write($out)"
	}
	r := New(config.StatusLineConfig{Command: command, TimeoutSec: 5}, t.TempDir())
	require.NotNil(t, r)

	out, err := r.Render(context.Background(), Snapshot{})
	require.NoError(t, err)
	assert.Contains(t, out, "stdout truncated at 64KB")
	assert.Less(t, len(out), 70*1024)
	assert.False(t, strings.Contains(out, strings.Repeat("s", 70000)))
}

func TestRenderDefault_Format(t *testing.T) {
	line := RenderDefault(Snapshot{
		Project:       "packetcode",
		GitBranch:     "main",
		Provider:      ProviderInfo{Slug: "codex", DisplayName: "Codex (ChatGPT)"},
		Model:         ModelInfo{ID: "gpt-5.6-sol"},
		ContextWindow: ContextInfo{Used: 42000, Max: 272000, UsedPercentage: 15},
		Operation:     OperationInfo{Active: true, Label: "thinking", ElapsedSeconds: 5, QueuedInputs: 1},
	})
	want := "[Codex (ChatGPT)·gpt-5.6-sol] 🟢 15% (42K/272K) | 📂 packetcode | 🌿 main | ◷ thinking 5s (+1 queued)"
	if line != want {
		t.Fatalf("RenderDefault mismatch:\n got: %q\nwant: %q", line, want)
	}

	// A paid chat still omits cost, and high context occupancy shows red.
	line2 := RenderDefault(Snapshot{
		WorkingDir:    "/tmp/app",
		Provider:      ProviderInfo{DisplayName: "OpenAI"},
		Model:         ModelInfo{ID: "gpt-5.5"},
		ContextWindow: ContextInfo{Used: 230000, Max: 272000, UsedPercentage: 85},
		Cost:          CostInfo{TotalCostUSD: 1.2345, HasPricing: true},
	})
	want2 := "[OpenAI·gpt-5.5] 🔴 85% (230K/272K) | 📂 app | 🌿 -"
	if line2 != want2 {
		t.Fatalf("RenderDefault mismatch:\n got: %q\nwant: %q", line2, want2)
	}
}

func TestRenderDefaultWidthIgnoresChatCost(t *testing.T) {
	snap := Snapshot{
		Project:       "packetcode",
		GitBranch:     "feature/long-branch-name",
		Provider:      ProviderInfo{DisplayName: "OpenAI"},
		Model:         ModelInfo{ID: "gpt-5.6-sol", ReasoningEffort: "high"},
		ContextWindow: ContextInfo{Used: 42000, Max: 272000, UsedPercentage: 15},
		Operation:     OperationInfo{Active: true, Label: "thinking", ElapsedSeconds: 5},
		Jobs:          JobsInfo{Active: 2},
	}
	for _, width := range []int{46, 68, 100, 180} {
		want := RenderDefaultWidth(snap, width)
		for _, amount := range []float64{0, 0.0003, 1.23} {
			paid := snap
			paid.Cost = CostInfo{HasPricing: true, TotalCostUSD: amount}
			assert.Equal(t, want, RenderDefaultWidth(paid, width))
		}
	}
}

func TestRenderDefaultWidth_KeepsCriticalStateOnOneLine(t *testing.T) {
	snap := Snapshot{
		Project:       "packetcode",
		GitBranch:     "feature/very-long-branch-name",
		Provider:      ProviderInfo{DisplayName: "Codex (ChatGPT)"},
		Model:         ModelInfo{ID: "gpt-5.6-sol"},
		ContextWindow: ContextInfo{Used: 42000, Max: 272000, UsedPercentage: 15},
		Jobs:          JobsInfo{Active: 2},
		Operation:     OperationInfo{Active: true, Label: "thinking", ElapsedSeconds: 5},
	}
	line := RenderDefaultWidth(snap, 70)
	assert.NotContains(t, line, "\n")
	assert.LessOrEqual(t, runewidth.StringWidth(line), 70)
	assert.Contains(t, line, "thinking")
	assert.Contains(t, line, "2 agents")
}

func TestRenderDefault_ShowsReasoningEffort(t *testing.T) {
	line := RenderDefault(Snapshot{
		Provider: ProviderInfo{DisplayName: "Codex"},
		Model: ModelInfo{
			ID:              "gpt-5.6-sol",
			ReasoningEffort: "high",
		},
	})
	assert.Contains(t, line, "● high · /effort")
}

func TestRenderDefaultUnknownContext(t *testing.T) {
	for _, tc := range []struct {
		used int
		want string
	}{
		{0, "ctx ?"},
		{312, "ctx ? (312 used)"},
		{12_400, "ctx ? (12K used)"},
	} {
		s := Snapshot{
			Model:         ModelInfo{ID: "local"},
			ContextWindow: ContextInfo{Used: tc.used, UsedPercentage: 100},
		}
		line := RenderDefault(s)
		assert.Contains(t, line, tc.want)
		assert.NotContains(t, line, "0K/0K")
		assert.NotContains(t, line, "%")
		assert.NotContains(t, line, "🔴")
		assert.NotContains(t, RenderDefaultWidth(s, 20), "%")
	}
}

func TestRenderDefaultPausedQueue(t *testing.T) {
	s := Snapshot{
		Model:     ModelInfo{ID: "local-model"},
		Operation: OperationInfo{QueuedInputs: 2, QueuePaused: true},
	}
	assert.Contains(t, RenderDefaultWidth(s, 68), "2 paused · /queue resume")
	assert.NotContains(t, RenderDefaultWidth(s, 26), "/queue")
	s.Model.ID = strings.Repeat("long-model-", 12)
	for _, width := range []int{18, 36, 68} {
		line := RenderDefaultWidth(s, width)
		assert.Contains(t, line, "2 paused")
		assert.LessOrEqual(t, runewidth.StringWidth(line), width)
	}
	s.Operation.Active = true
	s.Jobs.Active = 1
	line := RenderDefaultWidth(s, 68)
	assert.Contains(t, line, "2 paused")
	assert.Contains(t, line, "1 agent")
	assert.Contains(t, line, "working")
	assert.NotContains(t, line, "/queue resume")
	assert.NotContains(t, line, "queued")
	s.Operation.QueuedInputs = 0
	assert.NotContains(t, RenderDefault(s), "paused")
}

func TestPausedQueueKeepsExternalOperationJSONStable(t *testing.T) {
	op := OperationInfo{QueuedInputs: 3, QueuePaused: true}
	data, err := json.Marshal(op)
	require.NoError(t, err)
	assert.JSONEq(t, `{"active":false,"elapsed_seconds":0,"queued_inputs":3}`, string(data))
}
