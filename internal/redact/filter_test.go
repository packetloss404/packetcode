package redact

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFilterAcrossEveryBoundary(t *testing.T) {
	const key = "fixture/X+>?~"
	f := New(key)
	for _, text := range []string{key, "f%69xture%2fX%2b%3e%3f~", "fi\\u0078tu%72e\\/X+>?~",
		base64.StdEncoding.EncodeToString([]byte(key)), base64.URLEncoding.EncodeToString([]byte(key)),
		base64.RawStdEncoding.EncodeToString([]byte(key)), base64.RawURLEncoding.EncodeToString([]byte(key))} {
		require.Equal(t, "left [REDACTED] right", f.Text("left "+text+" right"))
		for split := 0; split <= len(text); split++ {
			first, tail, _ := f.Split("left " + text[:split])
			second, pending, _ := f.Split(tail + text[split:] + " right")
			got := first + second + pending
			require.NotContains(t, got, text)
			require.Contains(t, got, "left [REDACTED]")
			require.True(t, strings.HasSuffix(got, " right"))
		}
	}
}

func TestFilterLeavesSafeTextAndHandlesOverlaps(t *testing.T) {
	f := New("private-value", "private", "ababa", "example🔐value")
	require.Equal(t, "[REDACTED] [REDACTED]", f.Text("private-value abababa"))
	require.Equal(t, "[REDACTED]", f.Text("example\\uD83D\\uDD10value"))
	const input = "typical \\\\path | width: 50% | example\\uD83D\\uDD10zero | π 🔓"
	var got, pending string
	for _, r := range input {
		safe, tail, match := f.Split(pending + string(r))
		require.False(t, match)
		got += safe
		pending = tail
	}
	require.Equal(t, input, got+pending)
	require.Equal(t, "[REDACTED]", New("opaque%20literal").Text("opaque%20literal"))
	require.Equal(t, "password=[REDACTED]", (*Filter)(nil).Text("password=unknown"))
}

func TestShortPlaceholderOnlyMatchesCompleteWords(t *testing.T) {
	require.Equal(t, "test [REDACTED] not available", New("t").Text("test t not available"))
}
