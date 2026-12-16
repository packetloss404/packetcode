package session

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestRewindNativeEditsAndConflictChecks(t *testing.T) {
	for _, kind := range []string{"restore", "chat", "editor", "between", "backup", "missing", "save", "version", "undo", "outside"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			m := NewManager(t.TempDir())
			s, err := m.New("fake", "model")
			require.NoError(t, err)
			b := NewBackupManager(t.TempDir(), s.ID)
			path := filepath.Join(dir, "one.txt")
			other := filepath.Join(dir, "two.txt")
			require.NoError(t, os.WriteFile(path, []byte("original"), 0600))
			change := func(name, text string) {
				require.NoError(t, b.Backup(name))
				require.NoError(t, os.WriteFile(name, []byte(text), 0600))
				b.RecordWrite(name, []byte(text))
			}
			for _, msg := range []provider.Message{{Role: provider.RoleUser, Content: "start"}, {Role: provider.RoleAssistant, Content: "ready"}, {Role: provider.RoleUser, Content: "edit"}} {
				require.NoError(t, m.AddMessage(msg))
			}
			require.NoError(t, m.UpdateUsage(provider.Usage{InputTokens: 42, OutputTokens: 3}, 1, 1))
			s = m.Current()
			cp := b.Checkpoint()
			change(path, "v1")
			if kind == "between" {
				require.NoError(t, os.WriteFile(path, []byte("editor edit"), 0600))
			}
			change(path, "v2")
			change(other, "new")
			require.Len(t, cp.Paths(), 2)
			files := &cp
			switch kind {
			case "chat":
				files = nil
			case "editor":
				require.NoError(t, os.WriteFile(path, []byte("editor edit"), 0600))
			case "backup":
				require.NoError(t, os.WriteFile(b.stack[0].backupPath, []byte("corrupt"), 0600))
			case "missing":
				require.NoError(t, os.Remove(path))
			case "version":
				require.NoError(t, m.AddMessage(provider.Message{Role: provider.RoleAssistant, Content: "late"}))
			case "undo":
				_, err = b.Undo()
				require.NoError(t, err)
			case "outside":
				dir = t.TempDir()
			case "save":
				err := cp.restore(s.ID, dir, func() error { return errors.New("no space") })
				require.ErrorContains(t, err, "no space")
				require.Equal(t, "new", string(mustReadRewind(t, other)))
				require.Equal(t, "v2", string(mustReadRewind(t, path)))
				require.Equal(t, 3, b.Depth())
				return
			}
			next, err := m.Rewind(s.ID, s.UpdatedAt, 2, dir, files)
			if kind != "restore" && kind != "chat" {
				require.Error(t, err)
				require.Equal(t, s.ID, m.Current().ID)
				if kind != "undo" {
					require.Equal(t, "new", string(mustReadRewind(t, other)))
				}
				if kind == "editor" {
					require.Equal(t, "editor edit", string(mustReadRewind(t, path)))
				}
				return
			}
			require.NoError(t, err)
			require.NotEqual(t, s.ID, next.ID)
			require.Equal(t, s.Messages[:2], next.Messages)
			require.Zero(t, next.TokenUsage.TotalInput)
			old, err := m.Load(s.ID)
			require.NoError(t, err)
			require.Len(t, old.Messages, 3)
			require.EqualValues(t, 42, old.TokenUsage.TotalInput)
			if kind == "chat" {
				require.Equal(t, "new", string(mustReadRewind(t, other)))
				require.Equal(t, "v2", string(mustReadRewind(t, path)))
			} else {
				require.NoFileExists(t, other)
				require.Equal(t, "original", string(mustReadRewind(t, path)))
			}
		})
	}
}

func mustReadRewind(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	require.NoError(t, err)
	return data
}
