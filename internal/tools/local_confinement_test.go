package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// Exercise actual entry points, including position inference and the
// reference scan's independent scope_path. A parser must not open anything
// read_file could not read.
func checkLocalReaders(t *testing.T, root, path string, allow bool) {
	t.Helper()
	for _, tc := range []struct {
		tool Tool
		args map[string]any
	}{
		{NewReadFileTool(root), map[string]any{"path": path}},
		{NewListSymbolsTool(root), map[string]any{"path": path}},
		{NewFindDefinitionTool(root), map[string]any{"path": path, "line": 2, "column": 6}},
		{NewFindReferencesTool(root), map[string]any{"scope_path": path, "symbol": "Target"}},
		{NewGetDiagnosticsTool(root), map[string]any{"path": path}},
	} {
		raw, err := json.Marshal(tc.args)
		require.NoError(t, err)
		result, err := tc.tool.Execute(t.Context(), raw)
		require.NoError(t, err)
		require.Equal(t, !allow, result.IsError, "%s %s: %s", tc.tool.Name(), path, result.Content)
		if !allow {
			require.NotContains(t, result.Content, "OutsideMarker")
		} else if tc.tool.Name() == "get_diagnostics" {
			require.Equal(t, 1, result.Metadata["checked_files"])
		} else {
			require.Contains(t, result.Content, "Target")
		}
	}
}

func TestLocalConfinementReaders(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	require.NoError(t, os.Mkdir(root, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "ok.go"), []byte("package local\nfunc Target() {}\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(base, "outside.go"), []byte("package other\nfunc OutsideMarker() {}\n"), 0600))
	checkLocalReaders(t, root, "ok.go", true)
	checkLocalReaders(t, root, filepath.Join(root, "ok.go"), true)
	checkLocalReaders(t, root, "../outside.go", false)
	checkLocalReaders(t, root, filepath.Join(base, "outside.go"), false)
	t.Run("links", func(t *testing.T) {
		if err := os.Symlink(filepath.Join(root, "ok.go"), filepath.Join(root, "local.go")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		require.NoError(t, os.Symlink(filepath.Join(base, "outside.go"), filepath.Join(root, "external.go")))
		require.NoError(t, os.Symlink(base, filepath.Join(root, "external")))
		require.NoError(t, os.Symlink(root, filepath.Join(base, "workspace")))
		checkLocalReaders(t, root, "local.go", true)
		checkLocalReaders(t, root, "external.go", false)
		checkLocalReaders(t, root, "external/outside.go", false)
		checkLocalReaders(t, root, "external/project/ok.go", false)
		// A workspace opened via an alias still scans its real contents.
		checkLocalReaders(t, filepath.Join(base, "workspace"), "ok.go", true)
	})
}

func TestLocalConfinementBoundedSource(t *testing.T) {
	root := t.TempDir()
	name := filepath.Join(root, "large.go")
	require.NoError(t, os.WriteFile(name, []byte("package local\nfunc Target() {}\n"), 0600))
	require.NoError(t, os.Truncate(name, maxCodeIntelFileBytes+1))
	for _, tool := range []Tool{NewListSymbolsTool(root), NewGetDiagnosticsTool(root), NewFindReferencesTool(root)} {
		result, err := tool.Execute(t.Context(), json.RawMessage(`{"symbol":"Target"}`))
		require.NoError(t, err)
		require.False(t, result.IsError, result.Content)
		require.NotContains(t, result.Content, "large.go:")
	}
	result, err := NewFindDefinitionTool(root).Execute(t.Context(), json.RawMessage(`{"path":"large.go","line":2,"column":6}`))
	require.NoError(t, err)
	require.True(t, result.IsError)
}
