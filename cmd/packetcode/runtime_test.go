package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/mcp"
	"github.com/packetcode/packetcode/internal/provider/codex"
	"github.com/packetcode/packetcode/internal/session"
)

func testRuntimeConfig(t *testing.T) (*config.Config, packetRuntimeConfig) {
	t.Helper()
	root := t.TempDir()
	state := t.TempDir()
	cfg := config.Default()
	cfg.Default.Provider = "ollama"
	cfg.Default.Model = "llama-test"
	cfg.Providers["ollama"] = config.ProviderConfig{DefaultModel: "llama-test"}
	cfg.Providers["codex"] = config.ProviderConfig{DefaultModel: "codex-test"}
	return cfg, packetRuntimeConfig{
		Config:        cfg,
		Root:          root,
		SessionsDir:   filepath.Join(state, "sessions"),
		BackupsDir:    filepath.Join(state, "backups"),
		MCPServers:    []mcp.ServerConfig{},
		MCPServersSet: true,
		SystemPrompt:  "test prompt",
		DisableHooks:  true,
	}
}

func TestRuntimeProviderChangeWithoutModelUsesItsOwnDefault(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	_, opts := testRuntimeConfig(t)
	opts.DefaultProvider = "codex"
	rt, err := buildPacketRuntime(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	if rt.Model != "codex-test" {
		t.Fatalf("wrong model for %s: %q", rt.Provider, rt.Model)
	}
}

func TestRuntimeCodexWithoutSavedModelUsesSelectableCatalog(t *testing.T) {
	for _, tc := range []struct{ name, catalog, saved, want string }{
		{"hidden model skipped", `{"models":[{"slug":"legacy","visibility":"hide","priority":0},{"slug":"choice","visibility":"list","priority":1}]}`, "", "choice"},
		{"explicit legacy pin", `{"models":[{"slug":"legacy","visibility":"hide"},{"slug":"choice","visibility":"list"}]}`, "legacy", "legacy"},
		{"local fallback", `{"models":[]}`, "", codex.DefaultModel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useCodexCatalog(t, tc.catalog)
			cfg, opts := testRuntimeConfig(t)
			cfg.Providers["codex"] = config.ProviderConfig{DefaultModel: tc.saved}
			opts.ProviderOverride = "codex"
			opts.RegisterAllProviders = true
			rt, err := buildPacketRuntime(t.Context(), opts)
			require.NoError(t, err)
			t.Cleanup(func() { _ = rt.Close() })
			require.Equal(t, tc.want, rt.Model)
			require.Equal(t, "ollama", cfg.Default.Provider)
			require.Equal(t, tc.saved, cfg.Providers["codex"].DefaultModel)
		})
	}
}

func TestRuntimeOllamaInteractiveDiscoversOnlyWhenModelMissing(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	var tags atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			tags.Add(1)
			_, _ = io.WriteString(w, `{"models":[{"name":"installed"},{"name":"other"}]}`)
		case "/api/show":
			_, _ = io.WriteString(w, `{"capabilities":["tools"]}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	t.Setenv("PACKETCODE_OLLAMA_HOST", srv.URL)
	cfg, opts := testRuntimeConfig(t)
	cfg.Default = config.DefaultConfig{}
	delete(cfg.Providers, "ollama")
	opts.ProviderOverride = "ollama"
	_, err := buildPacketRuntime(t.Context(), opts)
	require.ErrorContains(t, err, "no model is configured")
	require.Zero(t, tags.Load())
	opts.RegisterAllProviders = true
	opts.ModelOverride = "pinned"
	rt, err := buildPacketRuntime(t.Context(), opts)
	require.NoError(t, err)
	require.NoError(t, rt.Close())
	require.Equal(t, "pinned", rt.Model)
	require.Zero(t, tags.Load())
	opts.ModelOverride = ""
	rt, err = buildPacketRuntime(t.Context(), opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = rt.Close() })
	require.Equal(t, "installed", rt.Model)
	models, ok := rt.Registry.CachedModels("ollama")
	require.True(t, ok)
	require.Len(t, models, 2)
	require.EqualValues(t, 1, tags.Load())
}

func TestRuntimeResumedProviderWithoutModelUsesItsOwnDefault(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	_, opts := testRuntimeConfig(t)
	saved, err := session.NewManager(opts.SessionsDir).New("codex", "")
	require.NoError(t, err)
	opts.ResumeID = saved.ID
	rt, err := buildPacketRuntime(t.Context(), opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = rt.Close() })
	require.Equal(t, "codex-test", rt.Model)
}

func TestBuildPacketRuntimeCreatesCompleteLocalSession(t *testing.T) {
	t.Setenv("PACKETCODE_BRAVE_SEARCH_API_KEY", "")
	_, opts := testRuntimeConfig(t)
	rt, err := buildPacketRuntime(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })

	if rt.Provider != "ollama" || rt.Model != "llama-test" {
		t.Fatalf("selected %s/%s", rt.Provider, rt.Model)
	}
	if rt.SessionID == "" || rt.CurrentSession() == nil {
		t.Fatal("runtime did not expose its persisted session")
	}
	_, web := rt.Tools.Get("web_search")
	require.False(t, web)
	for _, name := range []string{"read_file", "write_file", "patch_file", "execute_command", "todo_write", "skill", "fetch", "repo_map"} {
		if _, ok := rt.Tools.Get(name); !ok {
			t.Errorf("native tool %q is missing", name)
		}
	}
	if rt.NewAgent(nil) == nil {
		t.Fatal("NewAgent returned nil")
	}
}

func TestRuntimeSearchRequiresConfigurationAndApproval(t *testing.T) {
	t.Setenv("PACKETCODE_BRAVE_SEARCH_API_KEY", "test-search-credential")
	_, opts := testRuntimeConfig(t)
	rt, err := buildPacketRuntime(t.Context(), opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = rt.Close() })
	search, ok := rt.Tools.Get("web_search")
	require.True(t, ok)
	require.True(t, search.RequiresApproval())
	require.NotContains(t, search.Description()+string(search.Schema()), "test-search-credential")
}

func TestBuildPacketRuntimeResumeAndExplicitOverrides(t *testing.T) {
	cfg, opts := testRuntimeConfig(t)
	first, err := buildPacketRuntime(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	sessionID := first.SessionID
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	// Changed defaults must not rewrite the provider/model stored with a
	// resumed conversation.
	cfg.Default.Provider = "codex"
	cfg.Default.Model = "new-default"
	opts.ResumeID = sessionID
	resumed, err := buildPacketRuntime(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if !resumed.Resumed || resumed.Provider != "ollama" || resumed.Model != "llama-test" {
		t.Fatalf("resume selected %s/%s (resumed=%v)", resumed.Provider, resumed.Model, resumed.Resumed)
	}
	if err := resumed.Close(); err != nil {
		t.Fatal(err)
	}

	// An explicit provider override invalidates the old provider's model and
	// falls back to the new provider's configured default.
	opts.ProviderOverride = "codex"
	overridden, err := buildPacketRuntime(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = overridden.Close() })
	if overridden.Provider != "codex" || overridden.Model != "codex-test" {
		t.Fatalf("override selected %s/%s", overridden.Provider, overridden.Model)
	}
}

func TestRuntimeLocalWorkspaceBinding(t *testing.T) {
	_, opts := testRuntimeConfig(t)
	first, err := buildPacketRuntime(t.Context(), opts)
	require.NoError(t, err)
	opts.ResumeID = first.SessionID
	require.NoError(t, first.Close())
	opts.Root = t.TempDir()
	_, err = buildPacketRuntime(t.Context(), opts)
	require.ErrorContains(t, err, "belongs to local workspace")
}

func TestRuntimeJobSessionCannotActivateOrShadowParent(t *testing.T) {
	_, opts := testRuntimeConfig(t)
	parent, err := session.NewManager(opts.SessionsDir).NewForWorkspace("ollama", "llama-test", session.Workspace{WorkingDir: opts.Root})
	require.NoError(t, err)
	job := session.Session{ID: parent.ID + "-job-1234", Provider: parent.Provider, Model: parent.Model, WorkingDir: parent.WorkingDir}
	data, err := json.Marshal(job)
	require.NoError(t, err)
	path := filepath.Join(opts.SessionsDir, job.ID+".json")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	opts.ResumeID = parent.ID[:8]
	rt, err := buildPacketRuntime(t.Context(), opts)
	require.NoError(t, err)
	require.Equal(t, parent.ID, rt.SessionID)
	require.NoError(t, rt.Close())
	opts.ResumeID = job.ID
	_, err = buildPacketRuntime(t.Context(), opts)
	require.ErrorContains(t, err, "/fork "+job.ID)
	unchanged, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, data, unchanged)
}

func TestPacketRuntimeCloseIsReverseOrderAndIdempotent(t *testing.T) {
	_, opts := testRuntimeConfig(t)
	rt, err := buildPacketRuntime(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	wantErr := errors.New("cleanup failed")
	var order []int
	rt.AddCleanup(func() error { order = append(order, 1); return nil })
	rt.AddCleanup(func() error { order = append(order, 2); return wantErr })

	if err := rt.Close(); !errors.Is(err, wantErr) {
		t.Fatalf("Close error = %v", err)
	}
	if !reflect.DeepEqual(order, []int{2, 1}) {
		t.Fatalf("cleanup order = %v", order)
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("second Close = %v", err)
	}
	if !reflect.DeepEqual(order, []int{2, 1}) {
		t.Fatalf("cleanup ran twice: %v", order)
	}
}
