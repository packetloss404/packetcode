package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestCompactionRecoveryKeepsLaterTurnsAndBilling(t *testing.T) {
	dir := t.TempDir()
	m := NewManagerWithModelToolResultLimit(dir, 256)
	created, err := m.New("test", "m")
	require.NoError(t, err)
	require.NoError(t, m.AddMessage(provider.Message{Role: provider.RoleUser, Content: "original"}))
	require.NoError(t, m.AddMessage(provider.Message{Role: provider.RoleTool, Content: "full local result", ModelContent: "excerpt"}))
	before := m.Current()
	require.NoError(t, m.ReplaceMessagesAfterCompaction([]provider.Message{{Role: provider.RoleAssistant, Content: "summary"}}))
	later := provider.Message{Role: provider.RoleUser, Content: "later turn"}
	require.NoError(t, m.AddMessage(later))
	require.NoError(t, m.UpdateUsage(provider.Usage{InputTokens: 120, CacheReadInputTokens: 70, OutputTokens: 12}, 1, 2))
	cost := m.Current().Cost
	m = NewManager(dir)
	cur, err := m.Load(created.ID)
	require.NoError(t, err)
	require.True(t, cur.HasCompactionBackup())
	exported, err := json.Marshal(cur)
	require.NoError(t, err)
	require.NotContains(t, string(exported), "compaction_backup")
	fork, err := m.SaveFork(cur, "")
	require.NoError(t, err)
	require.False(t, fork.HasCompactionBackup())
	estimate := func(messages []provider.Message) int { return 20 * len(messages) }
	_, err = m.RestoreCompaction(fork.ID, estimate)
	require.Error(t, err)
	recovered, err := m.RestoreCompaction(created.ID, estimate)
	require.NoError(t, err)
	require.Equal(t, append(before.Messages, later), recovered.Messages)
	require.Equal(t, cost, recovered.Cost)
	require.Equal(t, cur.ContextSamples, recovered.ContextSamples)
	require.Equal(t, 2, recovered.Cache.CompactionGeneration)
	require.Equal(t, 120, recovered.TokenUsage.TotalInput)
	require.Equal(t, 70, recovered.TokenUsage.TotalCacheRead)
	require.Equal(t, 12, recovered.TokenUsage.TotalOutput)
	require.Equal(t, 60, recovered.TokenUsage.ContextTokens)
	require.True(t, recovered.TokenUsage.ContextEstimated)
	require.Zero(t, recovered.TokenUsage.ContextCacheRead)
	reloaded, err := NewManager(dir).Load(created.ID)
	require.NoError(t, err)
	require.Equal(t, recovered, reloaded)
	require.False(t, reloaded.HasCompactionBackup())
	_, err = m.RestoreCompaction(created.ID, estimate)
	require.Error(t, err)
}

func TestCompactionPreservesConcurrentAppendAndProjectionUpgrade(t *testing.T) {
	dir := t.TempDir()
	m := NewManagerWithModelToolResultLimit(dir, 4096)
	s, err := m.New("test", "m")
	require.NoError(t, err)
	full := strings.Repeat("a", 1024)
	result := provider.Message{Role: provider.RoleTool, Content: full}
	require.NoError(t, m.ReplaceMessages([]provider.Message{result, result}))
	plan, err := PrepareCompaction(s.ID, m.Current().Messages)
	require.NoError(t, err)
	job := provider.Message{Role: provider.RoleUser, Content: "job result"}
	require.NoError(t, m.AddMessage(job))
	summary := provider.Message{Role: provider.RoleAssistant, Content: "summary"}
	saved, err := m.CommitCompaction(plan, []provider.Message{summary, result})
	require.NoError(t, err)
	require.Equal(t, []provider.Message{summary, result, job}, saved.Messages)
	_, err = m.CommitCompaction(plan, []provider.Message{summary})
	require.ErrorContains(t, err, "changed")
	m = NewManagerWithModelToolResultLimit(dir, 512)
	reloaded, err := m.Load(s.ID)
	require.NoError(t, err)
	require.NotEmpty(t, reloaded.Messages[1].ModelContent)
	recovered, err := m.RestoreCompaction(s.ID, func([]provider.Message) int { return 3 })
	require.NoError(t, err)
	require.Len(t, recovered.Messages, 3)
	require.Equal(t, job, recovered.Messages[2])
	for _, msg := range recovered.Messages[:2] {
		require.Equal(t, full, msg.Content)
		require.NotEmpty(t, msg.ModelContent)
		require.LessOrEqual(t, len(msg.ModelContent), 512)
	}
}

func TestCompactionRecoveryRejectsStaleOrDamagedCopy(t *testing.T) {
	for _, change := range []string{"stale", "bad-length", "damaged", "write-error"} {
		t.Run(change, func(t *testing.T) {
			dir := t.TempDir()
			m := NewManager(dir)
			s, err := m.New("test", "m")
			require.NoError(t, err)
			require.NoError(t, m.AddMessage(provider.Message{Role: provider.RoleUser, Content: "question"}))
			require.NoError(t, m.ReplaceMessagesAfterCompaction([]provider.Message{{Role: provider.RoleAssistant, Content: "summary"}}))
			switch change {
			case "stale":
				m.current.Messages[0].Content = "edited"
			case "bad-length":
				m.current.recovery.Prefix = -1
			case "damaged":
				m.current.recovery.History[0] ^= 1
			case "write-error":
				name := filepath.Join(dir, s.ID+".json")
				require.NoError(t, os.Remove(name))
				require.NoError(t, os.Mkdir(name, 0700))
			}
			previous := m.Current()
			_, err = m.RestoreCompaction(s.ID, func([]provider.Message) int { return 7 })
			require.Error(t, err)
			require.Equal(t, previous, m.Current())
		})
	}
}
