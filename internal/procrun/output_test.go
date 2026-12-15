package procrun

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/redact"
)

func TestOutputMasksBeforeTruncation(t *testing.T) {
	const key = "fixture-sensitive/key"
	for _, spelling := range []string{key, "fixture-sensitive%2Fkey", "fixture-sensitive\\u002fkey"} {
		b := NewBoundedBuffer(24)
		_, err := b.Write([]byte("status " + spelling))
		require.NoError(t, err)
		out, cut := b.Redacted(redact.New(key))
		require.True(t, cut)
		require.Equal(t, "status ", out)
	}
	b := NewBoundedBuffer(24)
	_, err := b.Write([]byte(strings.Repeat("fake", 6)))
	require.NoError(t, err)
	out, cut := b.Redacted(redact.New("fake"))
	require.LessOrEqual(t, len(out), 24)
	require.True(t, cut)
}
