package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBackupBudgetRefusesUnsafeLocalEdits(t *testing.T) {
	cfg, opts := testRuntimeConfig(t)
	cfg.Behavior.BackupMaxBytes = 3
	cfg.Behavior.BackupPruneDisabled = true
	rt, err := buildPacketRuntime(t.Context(), opts)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, rt.Close()) })
	target := filepath.Join(opts.Root, "edit.txt")
	require.NoError(t, os.WriteFile(target, []byte("four"), 0600))
	for name, args := range map[string]string{
		"write_file": `{"path":"edit.txt","content":"x"}`,
		"patch_file": `{"path":"edit.txt","patches":[{"search":"four","replace":"x"}]}`,
	} {
		tool, ok := rt.Tools.Get(name)
		require.True(t, ok)
		result, err := tool.Execute(t.Context(), json.RawMessage(args))
		require.NoError(t, err)
		require.True(t, result.IsError)
		require.Contains(t, result.Content, "backup_max_bytes")
		require.Zero(t, rt.Backups.Depth())
		got, err := os.ReadFile(target)
		require.NoError(t, err)
		require.Equal(t, "four", string(got))
	}
}
