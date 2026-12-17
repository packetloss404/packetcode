package app

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/statusline"
)

func TestNativeStatusLinePausedDrafts(t *testing.T) {
	a := newTestApp(t).app
	a.resize(72, 24)
	a.streaming = true
	a.enqueueTurn(turnOptions{text: "draft 1"}, false)
	a.enqueueTurn(turnOptions{text: "draft 2"}, false)
	require.Contains(t, a.topbar.CustomLine(), "2 queued")
	a.parkCancelledQueue()
	require.Contains(t, a.topbar.CustomLine(), "2 paused")
	require.NotContains(t, a.topbar.CustomLine(), "/queue resume")

	a.streaming = false
	a.clearOperation()
	require.Contains(t, a.topbar.CustomLine(), "2 paused · /queue resume")
	a.handleQueueCommand([]string{"drop", "1"})
	require.Contains(t, a.topbar.CustomLine(), "1 paused · /queue resume")
	a.handleQueueCommand([]string{"take", "1"})
	require.NotContains(t, a.topbar.CustomLine(), "paused")
	require.NotContains(t, a.topbar.CustomLine(), "/queue resume")
}

func TestNativeStatusLineUnknownWindowAndCustomLine(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	r.prov.ctxWindow = 0
	a.resize(72, 24)
	require.Contains(t, a.topbar.CustomLine(), "ctx ?")
	require.NotContains(t, a.topbar.CustomLine(), "🟢")

	a.statusLine = statusline.New(config.StatusLineConfig{Command: "unused"}, r.tmp)
	a.topbar.SetCustomLine("owned by external command")
	a.enqueueTurn(turnOptions{text: "draft"}, false)
	a.pauseQueuedInputs()
	require.Equal(t, "owned by external command", a.topbar.CustomLine())
}
