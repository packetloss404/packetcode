package statusline

import (
	"encoding/base64"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
)

func TestStatusLineMasksSuccessAndError(t *testing.T) {
	const key = "synthetic/status+key"
	t.Setenv("PACKETCODE_TEST_API_KEY", key)
	encoded := base64.StdEncoding.EncodeToString([]byte(key))
	failure := "echo 'failed " + encoded + "' >&2; exit 3"
	if runtime.GOOS == "windows" {
		failure = "[Console]::Error.Write('failed " + encoded + "'); exit 3"
	}
	for _, tc := range []struct {
		command   string
		wantError bool
	}{
		{"echo 'ready synthetic%2fstatus%2bkey'", false},
		{failure, true},
		{"echo '" + key + "'; exit 3", true},
	} {
		r := New(config.StatusLineConfig{Command: tc.command, TimeoutSec: 30}, t.TempDir())
		out, err := r.Render(t.Context(), Snapshot{})
		if !tc.wantError {
			require.NoError(t, err)
			require.Equal(t, "ready [REDACTED]", out)
		} else {
			require.ErrorContains(t, err, "[REDACTED]")
			require.NotContains(t, err.Error(), key)
			require.NotContains(t, err.Error(), encoded)
			require.Empty(t, out)
		}
	}
}
