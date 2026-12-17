package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/ollama"
)

func TestOllamaPullProgressAndCompletion(t *testing.T) {
	r := newTestApp(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "POST" || req.URL.Path != "/api/pull" {
			t.Errorf("unexpected %v", req.URL)
		}
		_, _ = io.WriteString(w, "{\"status\":\"pulling layer\",\"total\":1000,\"completed\":125}\n{\"status\":\"success\"}\n")
	}))
	defer srv.Close()
	r.reg.Register(ollama.New(srv.URL))
	r.reg.SetCachedModels("ollama", []provider.Model{{ID: "old"}})
	a := r.app
	a.updateInner(tea.WindowSizeMsg{Width: 100, Height: 30})
	_, start := a.handleOllamaCommand([]string{"pull", "demo"})
	require.NotNil(t, start)
	_, duplicate := a.handleOllamaCommand([]string{"pull", "other"})
	require.Nil(t, duplicate)
	_, next := a.updateInner(start())
	require.NotNil(t, next)
	require.Contains(t, a.View(), "layer 12%")
	require.LessOrEqual(t, lipgloss.Width(a.ollamaPull.hint(18)), 18)
	require.False(t, a.streaming)
	_, _ = a.updateInner(next())
	require.Nil(t, a.ollamaPull)
	convContains(t, a, "pulled demo")
	_, ok := r.reg.CachedModels("ollama")
	require.False(t, ok)
}

func TestOllamaCancelDownload(t *testing.T) {
	r := newTestApp(t)
	disconnected := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, "{\"status\":\"pulling manifest\"}\n")
		w.(http.Flusher).Flush()
		select {
		case <-req.Context().Done():
			close(disconnected)
		case <-time.After(8 * time.Second):
		}
	}))
	defer srv.Close()
	r.reg.Register(ollama.New(srv.URL))
	a := r.app
	_, start := a.handleOllamaCommand([]string{"pull", "demo"})
	first := start()
	_, next := a.updateInner(first)
	_, _ = a.handleOllamaCommand([]string{"cancel"})
	require.Contains(t, a.ollamaPull.hint(60), "stopping")
	_, _ = a.updateInner(next())
	require.Nil(t, a.ollamaPull)
	convContains(t, a, "download request cancelled")
	require.NotContains(t, convText(a), "pulled demo")
	_, replay := a.updateInner(first)
	require.Nil(t, replay)
	select {
	case <-disconnected:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not close pull stream")
	}
}

func TestOllamaRemovalRechecksOwnershipAfterTags(t *testing.T) {
	r := newTestApp(t)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != "/api/tags" {
			t.Errorf("model became active but received %s %s", req.Method, req.URL)
			return
		}
		if requests.Add(1) == 2 {
			// Switch while the async confirmation is waiting on /api/tags.
			if err := r.reg.SetActive("ollama", "demo:latest"); err != nil {
				t.Error(err)
			}
		}
		_, _ = io.WriteString(w, `{"models":[{"name":"demo:latest","digest":"first","size":1024}]}`)
	}))
	defer srv.Close()
	r.reg.Register(ollama.New(srv.URL))
	_, cmd := r.app.handleOllamaCommand([]string{"remove", "demo"})
	resolveCmd(t, r.app, cmd)
	_, cmd = r.app.handleOllamaCommand([]string{"remove", "demo", "--yes"})
	resolveCmd(t, r.app, cmd)
	require.Equal(t, int32(2), requests.Load())
	convContains(t, r.app, "removal cancelled")
}

func TestOllamaRemoveRequiresFreshMatchingPreview(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	var deletes, rev atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.Method + " " + req.URL.Path {
		case "GET /api/tags":
			_, _ = fmt.Fprintf(w, `{"models":[{"name":"demo:latest","digest":"version-%d","size":4500000}]}`, rev.Load())
		case "DELETE /api/delete":
			var body map[string]string
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body["model"] != "demo:latest" {
				t.Errorf("wrong removal body %v", body)
			}
			deletes.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected %v", req.URL)
		}
	}))
	defer srv.Close()
	p := ollama.New(srv.URL)
	r.reg.Register(p)
	run := func(args string) {
		t.Helper()
		_, cmd := a.handleOllamaCommand(strings.Fields(args))
		resolveCmd(t, a, cmd)
	}
	require.True(t, literalCommandInput("ollama", []string{"remove", "demo", "--yes"}))
	run("remove demo --yes")
	run("remove demo")
	convContains(t, a, "version-0")
	run("remove other --yes")
	run("remove demo --yes")
	run("remove demo")
	a.ollamaRemoval.expires = time.Now().Add(-time.Second)
	run("remove demo --yes")
	run("remove demo")
	rev.Add(1)
	run("remove demo --yes")
	convContains(t, a, "installed model changed")
	run("remove demo")
	_, err := r.sessions.New("fake", "fake-model")
	require.NoError(t, err)
	run("remove demo --yes")
	run("remove demo")
	require.NoError(t, r.reg.SetActive("ollama", "registry.ollama.ai/library/demo:latest"))
	run("remove demo --yes")
	convContains(t, a, "switch away")
	require.Zero(t, deletes.Load())
	require.NoError(t, r.reg.SetActive("fake", "fake-model"))
	r.reg.SetCachedModels("ollama", []provider.Model{{ID: "demo:latest"}})
	run("remove demo")
	run("remove demo --yes")
	run("remove demo --yes")
	require.Equal(t, int32(1), deletes.Load())
	_, ok := r.reg.CachedModels("ollama")
	require.False(t, ok)
	convContains(t, a, "removed demo:latest")
}
