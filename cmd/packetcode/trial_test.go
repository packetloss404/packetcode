package main

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
)

func TestTrialCommandRequiresExplicitPreviewID(t *testing.T) {
	t.Setenv(config.HomeEnv, t.TempDir())
	var out, diagnostics bytes.Buffer
	require.Equal(t, 0, runTrialCommand([]string{"preview", "--help"}, &out, &diagnostics))
	require.Contains(t, out.String(), "--confirm")
	require.Empty(t, diagnostics.String())
	for _, args := range [][]string{
		{"run", "--base", "HEAD^", "--candidate", "HEAD", "--test", ".::TestFoo"},
		{"preview", "--base", "HEAD^", "--candidate", "HEAD", "--test", ".::TestFoo", "--confirm", "stale"},
		{"preview", "--base", "HEAD^", "--candidate", "HEAD", "--test", ".::TestFoo", "--", "extra"},
	} {
		out.Reset()
		diagnostics.Reset()
		require.Equal(t, 2, runTrialCommand(args, &out, &diagnostics))
		require.Empty(t, out.String())
		require.Contains(t, diagnostics.String(), "usage")
	}
}
