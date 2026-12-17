//go:build linux || darwin

package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/testwait"
)

func TestLocalConfinementSpecialFiles(t *testing.T) {
	root := t.TempDir()
	pipe := filepath.Join(root, "pipe.go")
	require.NoError(t, syscall.Mkfifo(pipe, 0600))
	// A FIFO has no size. Readers have to reject it before open, including
	// when an implicit workspace walk encounters an apparent source file.
	for _, tc := range []struct {
		tool Tool
		raw  string
		scan bool
	}{
		{NewListSymbolsTool(root), `{"path":"pipe.go"}`, false},
		{NewGetDiagnosticsTool(root), `{"path":"pipe.go"}`, false},
		{NewFindReferencesTool(root), `{"symbol":"Target","scope_path":"pipe.go"}`, false},
		{NewFindDefinitionTool(root), `{"path":"pipe.go","line":1}`, false},
		{NewListSymbolsTool(root), `{}`, true},
		{NewGetDiagnosticsTool(root), `{}`, true},
		{NewFindReferencesTool(root), `{"symbol":"Target"}`, true},
		{NewWriteFileTool(root, nil), `{"path":"pipe.go","content":"never"}`, false},
	} {
		done := make(chan struct{})
		var res ToolResult
		var err error
		go func() {
			defer close(done)
			res, err = tc.tool.Execute(t.Context(), json.RawMessage(tc.raw))
		}()
		select {
		case <-done:
			require.NoError(t, err)
			require.Equal(t, !tc.scan, res.IsError, "%s: %s", tc.tool.Name(), res.Content)
			if tc.scan {
				require.NotContains(t, res.Content, "pipe.go")
			}
		case <-time.After(testwait.Timeout(2 * time.Second)):
			if writer, err := os.OpenFile(pipe, os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil {
				_ = writer.Close()
			}
			t.Fatalf("%s blocked on a FIFO", tc.tool.Name())
		}
	}
}
