package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/session"
)

func TestStaleWriteAndPatchGuard(t *testing.T) {
	for _, kind := range []string{"write", "patch", "deleted", "slice", "empty", "own-write", "missing"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			b := session.NewBackupManager(t.TempDir(), "chat")
			read := NewReadFileTool(root, b)
			write := NewWriteFileTool(root, b)
			patch := NewPatchFileTool(root, b)
			run := func(tool Tool, raw string) ToolResult {
				result, err := tool.Execute(t.Context(), json.RawMessage(raw))
				require.NoError(t, err)
				return result
			}
			path := filepath.Join(root, "file")
			old := "first\nhello"
			if kind == "empty" {
				old = ""
			}
			if kind != "missing" {
				require.NoError(t, os.WriteFile(path, []byte(old), 0600))
			}
			const readArg = `{"path":"file","end_line":1}`
			const writeArg = `{"path":"file","content":"replacement"}`
			const patchArg = `{"path":"file","patches":[{"search":"first","replace":"changed"}]}`
			result := run(read, readArg)
			require.Equal(t, kind == "missing", result.IsError)
			if kind == "own-write" {
				require.False(t, run(patch, patchArg).IsError)
				require.False(t, run(write, writeArg).IsError)
			}
			depth := b.Depth()
			if kind == "deleted" {
				require.NoError(t, os.Remove(path))
			} else {
				rewrite := "first\nworld"
				st, _ := os.Stat(path)
				require.NoError(t, os.WriteFile(path, []byte(rewrite), 0600))
				if st != nil {
					require.NoError(t, os.Chtimes(path, st.ModTime(), st.ModTime()))
				}
			}
			if kind == "patch" {
				result = run(patch, patchArg)
			} else {
				result = run(write, writeArg)
			}
			require.True(t, result.IsError, result.Content)
			require.Contains(t, result.Content, "re-read first")
			require.Equal(t, depth, b.Depth())
			if kind == "own-write" {
				_, err := b.Undo()
				require.Error(t, err)
				require.Equal(t, depth, b.Depth())
			}
			if kind == "deleted" {
				require.NoFileExists(t, path)
			} else {
				data, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Equal(t, "first\nworld", string(data))
			}
			run(read, readArg)
			result = run(write, writeArg)
			require.False(t, result.IsError, result.Content)
			require.Equal(t, depth+1, b.Depth())
		})
	}
}

func TestStaleWriteSessionIsolation(t *testing.T) {
	root := t.TempDir()
	b := session.NewBackupManager(t.TempDir(), "first")
	read, write := NewReadFileTool(root, b), NewWriteFileTool(root, b)
	path := filepath.Join(root, "file")
	require.NoError(t, os.WriteFile(path, []byte("original"), 0600))
	result, err := read.Execute(t.Context(), json.RawMessage(`{"path":"file"}`))
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.NoError(t, os.WriteFile(path, []byte("outside"), 0600))
	require.NoError(t, b.SwitchSession("second"))
	result, err = write.Execute(t.Context(), json.RawMessage(`{"path":"file","content":"second chat"}`))
	require.NoError(t, err)
	require.False(t, result.IsError, result.Content)
}

func TestStaleWriteRejectsRetargetedAlias(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"a", "b"} {
		require.NoError(t, os.Mkdir(filepath.Join(root, dir), 0700))
		require.NoError(t, os.WriteFile(filepath.Join(root, dir, "file"), []byte("before"), 0600))
	}
	link := filepath.Join(root, "alias")
	if err := os.Symlink(filepath.Join(root, "a"), link); err != nil {
		t.Skip(err)
	}
	b := session.NewBackupManager(t.TempDir(), "first")
	read, write := NewReadFileTool(root, b), NewWriteFileTool(root, b)
	result, err := read.Execute(t.Context(), json.RawMessage(`{"path":"alias/file"}`))
	require.NoError(t, err)
	require.False(t, result.IsError, result.Content)
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(filepath.Join(root, "b"), link))
	result, err = write.Execute(t.Context(), json.RawMessage(`{"path":"alias/file","content":"replacement"}`))
	require.NoError(t, err)
	require.True(t, result.IsError)
	require.Contains(t, result.Content, "re-read first")
}
