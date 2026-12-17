package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/computers"
)

func setupSearchTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() { greet() }\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "util.go"), []byte("package main\n\nfunc greet() {}\n"), 0o644))

	require.NoError(t, os.MkdirAll(filepath.Join(root, "node_modules"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "node_modules", "noise.go"), []byte("greet here too"), 0o644))

	require.NoError(t, os.MkdirAll(filepath.Join(root, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "sub", "more.txt"), []byte("greet in text\n"), 0o644))
	return root
}

func TestSearchCodebase_FindsMatches(t *testing.T) {
	tool := NewSearchCodebaseTool(setupSearchTree(t))
	body, _ := json.Marshal(map[string]any{"pattern": "greet"})
	res, err := tool.Execute(context.Background(), body)
	require.NoError(t, err)
	assert.False(t, res.IsError)
	assert.Contains(t, res.Content, "greet")
	assert.NotContains(t, res.Content, "node_modules", "skipped dirs must not appear in results")
}

func TestSearchCodebase_NoMatches(t *testing.T) {
	tool := NewSearchCodebaseTool(setupSearchTree(t))
	body, _ := json.Marshal(map[string]any{"pattern": "definitely-not-here-xyz"})
	res, err := tool.Execute(context.Background(), body)
	require.NoError(t, err)
	assert.Contains(t, res.Content, "No matches")
}

func TestSearchCodebase_GlobFilter(t *testing.T) {
	tool := NewSearchCodebaseTool(setupSearchTree(t))
	body, _ := json.Marshal(map[string]any{"pattern": "greet", "file_glob": "*.go"})
	res, err := tool.Execute(context.Background(), body)
	require.NoError(t, err)
	assert.NotContains(t, res.Content, ".txt", "glob should restrict to .go files")
}

func TestSearchCodebase_GoFallbackGlobMatchesRelativePath(t *testing.T) {
	tool := NewSearchCodebaseTool(setupSearchTree(t))
	tool.rgOnce.Do(func() { tool.rgPath = "" })
	body, _ := json.Marshal(map[string]any{"pattern": "greet", "file_glob": "**/*.go"})
	res, err := tool.Execute(context.Background(), body)
	require.NoError(t, err)
	assert.Contains(t, res.Content, "main.go")
	assert.NotContains(t, res.Content, ".txt", "glob should restrict to .go files")
}

func TestSearchCodebase_EmptyPattern(t *testing.T) {
	tool := NewSearchCodebaseTool(t.TempDir())
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"pattern":""}`))
	require.NoError(t, err)
	assert.True(t, res.IsError)
}

// A nil backend leaves Root empty, and the local walker resolves "" to the
// process working directory — so the failure mode is not "no results" but a
// search of whatever tree the binary happens to be running in.
func TestSearchCodebase_NilBackendIsAnErrorNotACWDSearch(t *testing.T) {
	tool := NewSearchCodebaseToolWithBackend(nil)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"pattern":"func "}`))
	require.NoError(t, err)
	assert.True(t, res.IsError)
	assert.Contains(t, res.Content, "runtime backend is nil")
	assert.NotContains(t, res.Content, "Found ")
}

func TestSearchLimitsAllEngines(t *testing.T) {
	root := t.TempDir()
	backend, err := computers.NewLocalBackend(root)
	require.NoError(t, err)
	for _, engine := range []string{"go-fallback", "remote-filesystem", "ripgrep"} {
		t.Run(engine, func(t *testing.T) {
			tool := NewSearchCodebaseTool(root)
			switch engine {
			case "go-fallback":
				tool.rgOnce.Do(func() {})
			case "remote-filesystem":
				tool = NewSearchCodebaseToolWithBackend(backend)
			case "ripgrep":
				if tool.ripgrepPath() == "" {
					t.Skip("ripgrep unavailable")
				}
			}
			for _, tc := range []struct {
				request, count, limit int
			}{
				{0, 0, defaultSearchMax},
				{2, 2, 2},
				{2, 3, 2},
				{-1, defaultSearchMax + 1, defaultSearchMax},
				{maxSearchMax + 1, maxSearchMax + 1, maxSearchMax},
			} {
				data := strings.Repeat("needle\n", tc.count)
				require.NoError(t, os.WriteFile(filepath.Join(root, "a.txt"), []byte(data), 0600))
				body := fmt.Sprintf(`{"pattern":"needle","max_results":%d}`, tc.request)
				res, err := tool.Execute(t.Context(), json.RawMessage(body))
				require.NoError(t, err)
				require.False(t, res.IsError, res.Content)
				require.Equal(t, engine, res.Metadata["engine"])
				require.Equal(t, tc.limit, res.Metadata["limit"])
				require.Equal(t, tc.count > tc.limit, res.Metadata["truncated"])
				require.Equal(t, tc.count > tc.limit, strings.Contains(res.Content, "output truncated"))
				require.Equal(t, min(tc.limit, tc.count), res.Metadata["match_count"])
				require.Equal(t, min(tc.limit, tc.count), strings.Count(res.Content, ":needle\n"))
				if tc.limit == maxSearchMax {
					require.Contains(t, res.Content, "hard cap")
					require.NotContains(t, res.Content, "raise max_results")
				}
			}
			require.NoError(t, os.WriteFile(filepath.Join(root, "a.txt"), []byte("text\n"), 0600))
			res, err := tool.Execute(t.Context(), json.RawMessage(`{"pattern":"^","max_results":1}`))
			require.NoError(t, err)
			require.Equal(t, 1, res.Metadata["match_count"])
			require.Equal(t, false, res.Metadata["truncated"])
		})
	}
}

func TestSearchByteLimitKeepsWholeMatches(t *testing.T) {
	results := searchResults{limit: 5}
	require.True(t, results.add(strings.Repeat("x", maxSearchBytes-1)))
	require.False(t, results.truncated)
	require.False(t, results.add("omitted"))
	res := results.result("x", "go-fallback")
	require.Equal(t, true, res.Metadata["truncated"])
	require.Equal(t, 1, res.Metadata["match_count"])
	require.Contains(t, res.Content, "4 MiB")
	require.NotContains(t, res.Content, "omitted")
}
