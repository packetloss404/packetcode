package app

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider/subq"
)

func TestSubQCatalogFallbackVisibleUntilRefresh(t *testing.T) {
	var ready atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if ready.Load() {
			_, _ = io.WriteString(w, `{"data":[{"id":"subq-savant-1.4"},{"id":"subq-savant-1.5"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"data":[]}`)
	}))
	defer srv.Close()
	r := newTestApp(t)
	r.reg.Register(subq.NewWithBaseURL(srv.URL, "synthetic"))
	require.NoError(t, r.reg.SetActive(subq.Slug, subq.DefaultModel))
	a := r.app
	a.resize(100, 30)
	resolveCmd(t, a, routeKey(t, a, "alt+m"))
	checkSetup := func() string {
		ms, ok := r.reg.CachedModels(subq.Slug)
		require.True(t, ok)
		var out bytes.Buffer
		renderSetupModels(&out, ms, len(ms))
		return out.String()
	}
	require.Contains(t, checkSetup(), "fallback")
	require.Contains(t, a.picker.View(), "catalog unavailable")
	a.picker.Resize(65, 16)
	require.Contains(t, strings.ToLower(a.picker.View()), "fallback")
	a.picker.Resize(100, 30)
	ready.Store(true)
	_, refresh := a.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	resolveCmd(t, a, refresh)
	require.NotContains(t, checkSetup(), "fallback")
	require.NotContains(t, a.picker.View(), "catalog unavailable")
	require.Contains(t, a.picker.View(), subq.Savant15)
	require.Equal(t, subq.DefaultModel, a.picker.CursorID())
	require.Empty(t, r.reg.ActiveModelNotices())
}
