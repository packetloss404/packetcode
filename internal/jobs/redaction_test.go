package jobs

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/tools"
)

func TestToolArtifactMasksBeforeClippingWithoutChangingToolInput(t *testing.T) {
	const key = "synthetic-artifact/hidden"
	encoded := base64.RawStdEncoding.EncodeToString([]byte(key))
	f := redact.New(key)
	call := provider.ToolCall{Name: "patch_file", Arguments: "{\"path\":\"dir/synthetic-artifact\\/hidden\"}"}
	res := tools.ToolResult{
		Content:  "patch result\n\n" + strings.Repeat("a", maxArtifactPreview-12) + key + " more",
		Metadata: map[string]any{"result": []any{encoded, []string{key}}, "password": "unknown-value", "count": 12, "note": strings.Repeat("a", 502) + key},
	}
	a := appendToolArtifact(f, nil, call, res, time.Now())
	require.Len(t, a, 1)
	require.Equal(t, "dir/[REDACTED]", a[0].Path)
	require.Equal(t, 12, a[0].Metadata["count"])
	require.Equal(t, len(res.Content), a[0].SizeBytes)
	require.Contains(t, a[0].Preview, "[REDACTED]")
	data, err := json.Marshal(a)
	require.NoError(t, err)
	for _, s := range []string{"synthetic", encoded, "unknown-value"} {
		require.NotContains(t, string(data), s)
	}
	require.Contains(t, res.Content, key)
	require.Equal(t, "unknown-value", res.Metadata["password"])
	require.Contains(t, call.Arguments, "synthetic-artifact")
}

func TestJobRecordMasksProviderSummaryAndFailure(t *testing.T) {
	const key = "synthetic-job/credential"
	for _, failure := range []bool{false, true} {
		events := []provider.StreamEvent{
			{Type: provider.EventTextDelta, TextDelta: "working synthetic-"},
			{Type: provider.EventTextDelta, TextDelta: "job%2fcredential"},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}},
		}
		if failure {
			events[2] = provider.StreamEvent{Type: provider.EventError, Error: errors.New("denied " + base64.StdEncoding.EncodeToString([]byte(key)))}
		}
		m, _ := newTestManager(t, &scriptedProvider{turns: [][]provider.StreamEvent{events}}, func(c *Config) { c.OutputFilter = redact.New(key) })
		job, err := m.Spawn(SpawnRequest{Prompt: "do a check"})
		require.Nil(t, err)
		_, ok := m.WaitForJob(job.ID, 15*time.Second)
		require.True(t, ok)
		// The terminal record has its own persistence boundary.
		require.NoError(t, m.Shutdown(10*time.Second))
		record, readErr := os.ReadFile(filepath.Join(m.cfg.JobsDir, job.ID+".json"))
		require.NoError(t, readErr)
		require.NotContains(t, string(record), "synthetic-job")
		require.NotContains(t, string(record), base64.StdEncoding.EncodeToString([]byte(key)))
		var saved persistedJob
		require.NoError(t, json.Unmarshal(record, &saved))
		if failure {
			require.Equal(t, "denied [REDACTED]", saved.Error)
			require.Len(t, saved.Artifacts, 1)
			require.Equal(t, saved.Error, saved.Artifacts[0].Summary)
		} else {
			require.Equal(t, "working [REDACTED]", saved.Summary)
		}
	}
}
