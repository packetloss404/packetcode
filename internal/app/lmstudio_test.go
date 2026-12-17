package app

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/discover"
	"github.com/packetcode/packetcode/internal/provider"
)

func TestLMStudioSetupAndSelection(t *testing.T) {
	r := newTestApp(t)
	t.Setenv(config.HomeEnv, t.TempDir())
	t.Setenv("PACKETCODE_LMSTUDIO_API_KEY", "ignored-synthetic-key")
	path, err := config.ConfigPath()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte("[discovery]\nlmstudio = true\n"), 0600))
	cfg, err := config.Load()
	require.NoError(t, err)
	require.Empty(t, cfg.CompatProblems())
	require.True(t, cfg.DiscoversLMStudio())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "" || req.Method != "GET" {
			t.Error("unexpected LM Studio request")
		}
		fmt.Fprint(w, `{"models":[{"type":"llm","key":"example","loaded_instances":[{"id":"loaded","config":{"context_length":4096}}]}]}`)
	}))
	defer srv.Close()
	local, err := discover.LMStudioAt(context.Background(), srv.URL)
	require.NoError(t, err)
	factories := FactoryMap{"lmstudio": func(key string) provider.Provider {
		require.Empty(t, key)
		return local
	}}
	var out bytes.Buffer
	setup, err := RunSetup(strings.NewReader("1\n1\n"), &out, cfg, factories)
	require.NoError(t, err)
	require.Equal(t, "loaded", setup.Model)
	require.Contains(t, out.String(), "keyless")
	cfg, err = config.Load()
	require.NoError(t, err)
	require.True(t, cfg.DiscoversLMStudio())
	require.Empty(t, cfg.Providers["lmstudio"].APIKey)
	require.Equal(t, "loaded", cfg.Default.Model)

	a := r.app
	a.deps.Config, a.deps.Factories = cfg, factories
	r.reg.Register(local)
	r.reg.SetCachedModels(local.Slug(), local.Models())
	items := providerItems([]provider.Provider{local}, cfg, "fake")
	require.Contains(t, items[0].Detail, "local")
	require.NotContains(t, items[0].Detail, "key")
	require.Contains(t, modelItems(local.Models(), "", local)[0].Detail, "no tools · local")
	a.openProviderKeyPrompt("lmstudio")
	convContains(t, a, "keyless")
	cfg.Default.Model = "unloaded"
	require.NoError(t, a.applyProviderSwitch("lmstudio"))
	convContains(t, a, "saved LM Studio instance is unavailable")
	require.Error(t, a.applyModelSwitch("unloaded"))
	p, id := r.reg.Active()
	require.Same(t, local, p)
	require.Equal(t, "loaded", id)
}
