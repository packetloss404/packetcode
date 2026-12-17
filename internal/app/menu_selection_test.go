package app

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/testwait"
)

func TestMenuSwitchPersistsPairAndOnlySelectedPreferences(t *testing.T) {
	r := newTestApp(t)
	path, err := config.ConfigPath()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, []byte("# hand edited\n[behavior]\ntrust_mode = false\nmax_input_rows = 17\n"), 0600))
	r.cfg.Behavior.TrustMode = true
	r.reg.SetCachedModels("fake", r.prov.models)
	require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleUser, Content: "prior prompt"}))
	r.app.handleModelCommand([]string{"fake-mini"})
	saved, err := r.sessions.Load(r.sessions.Current().ID)
	require.NoError(t, err)
	require.Equal(t, "fake-mini", saved.Model)
	require.Equal(t, "prior prompt", saved.Messages[0].Content)
	r.cfg.Providers["second"] = config.ProviderConfig{DefaultModel: "next"}
	r.reg.Register(&fakeProvider{slug: "second"})
	r.app.handleProviderCommand([]string{"second"})
	saved, err = r.sessions.Load(saved.ID)
	require.NoError(t, err)
	require.Equal(t, "second", saved.Provider)
	require.Equal(t, "next", saved.Model)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(data), "# hand edited")
	require.Contains(t, string(data), "trust_mode = false")
	require.Contains(t, string(data), "max_input_rows = 17")
	require.NotContains(t, string(data), "sk-test")
	require.True(t, r.cfg.Behavior.TrustMode)
}

func TestMenuInvalidArgumentsDoNotSwitch(t *testing.T) {
	r := newTestApp(t)
	r.reg.SetCachedModels("fake", r.prov.models)
	r.reg.Register(&fakeProvider{slug: "second"})
	r.cfg.Providers["second"] = config.ProviderConfig{DefaultModel: "next"}
	r.app.handleModelCommand([]string{"fake-mini", "extra"})
	r.app.handleProviderCommand([]string{"second", "extra"})
	p, id := r.reg.Active()
	require.Equal(t, "fake", p.Slug())
	require.Equal(t, "fake-model", id)
	convContains(t, r.app, "usage: /model")
	convContains(t, r.app, "usage: /provider")
}

func TestMenuPickerOwnsNavigationAndCancel(t *testing.T) {
	r := newTestApp(t)
	r.app.input.SetValue("keep draft")
	r.reg.Register(&fakeProvider{slug: "second"})
	routeKey(t, r.app, "ctrl+p")
	r.app.handleKey(tea.KeyMsg{Type: tea.KeyDown})
	require.Equal(t, "second", r.app.picker.CursorID())
	routeKey(t, r.app, "ctrl+p")
	require.Equal(t, "fake", r.app.picker.CursorID())
	_, cmd := r.app.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
	require.Nil(t, cmd)
	require.False(t, r.app.picker.Visible())
	require.Equal(t, "keep draft", r.app.input.Value())
}

func TestMenuSelectionCannotEscapeReopenedPicker(t *testing.T) {
	r := newTestApp(t)
	r.reg.SetCachedModels("fake", r.prov.models)
	routeKey(t, r.app, "alt+m")
	r.app.handleKey(tea.KeyMsg{Type: tea.KeyDown})
	old := routeKey(t, r.app, "enter")
	require.NotNil(t, old)
	routeKey(t, r.app, "ctrl+p")
	resolveCmd(t, r.app, old)
	_, id := r.reg.Active()
	require.Equal(t, "fake-model", id)
	require.True(t, r.app.picker.Visible())
	require.Equal(t, "provider", r.app.picker.ID())
}

func TestMenuValidationIgnoresEditedOrCancelledKey(t *testing.T) {
	for _, key := range []tea.KeyMsg{{Type: tea.KeyRunes, Runes: []rune("z")}, {Type: tea.KeyEsc}, {Type: tea.KeyCtrlC}} {
		t.Run(key.String(), func(t *testing.T) {
			r := newTestApp(t)
			r.app.deps.Factories = FactoryMap{"second": func(string) provider.Provider { return &fakeProvider{slug: "second"} }}
			r.app.openProviderKeyPrompt("second")
			r.app.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("synthetic-test-value")})
			submit := routeKey(t, r.app, "enter")
			require.NotNil(t, submit)
			_, validate := r.app.updateInner(submit())
			require.NotNil(t, validate)
			late := validate()
			r.app.handleKey(key)
			r.app.Update(late)
			require.Empty(t, r.cfg.GetProviderKey("second"))
			_, registered := r.reg.Get("second")
			require.False(t, registered)
		})
	}
}

func TestMenuProviderErrorsOmitReflectedCredential(t *testing.T) {
	const key = "synthetic-secret-value"
	r := newTestApp(t)
	r.app.deps.Factories = FactoryMap{"second": func(string) provider.Provider {
		return setupProvider{slug: "second", validateErr: errors.New("denied " + key)}
	}}
	r.app.openProviderKeyPrompt("second")
	r.app.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
	_, validate := r.app.updateInner(routeKey(t, r.app, "enter")())
	require.NotNil(t, validate)
	r.app.Update(validate())
	require.True(t, r.app.prompt.Visible())
	require.False(t, strings.Contains(r.app.prompt.View(), key))
}

func runSelection(t *testing.T, a *App, command, arg string) {
	t.Helper()
	_, cmd := a.handleSlashCommand(command, []string{arg}, "/"+command+" "+arg)
	if cmd != nil {
		newDrainPump(t, a, cmd).RunUntil(3*time.Second, func() bool { return !a.streaming })
	}
	require.False(t, a.streaming)
}

func TestMenuCatalogIsAsyncAndIgnoresCancelledResponse(t *testing.T) {
	r := newTestApp(t)
	_, cmd := r.app.handleModelCommand([]string{"fake-mini"})
	require.NotNil(t, cmd)
	require.Zero(t, atomic.LoadInt32(&r.prov.listCalls))
	require.True(t, r.app.streaming)
	var reply catalogSwitchDone
	for _, work := range cmd().(tea.BatchMsg) {
		if msg, ok := work().(catalogSwitchDone); ok {
			reply = msg
		}
	}
	require.NotNil(t, reply.pending)
	r.app.queueInput("pending")
	routeKey(t, r.app, "esc")
	require.False(t, r.app.streaming)
	require.True(t, r.app.queuePaused)
	r.app.Update(reply)
	_, model := r.reg.Active()
	require.Equal(t, "fake-model", model)
	require.Len(t, r.app.queuedInputs, 1)
}

func TestMenuLookupRefreshesStaleCatalog(t *testing.T) {
	r := newTestApp(t)
	r.reg.SetCachedModels("fake", []provider.Model{{ID: "fake-model"}})
	runSelection(t, r.app, "model", "fake-mini")
	_, id := r.reg.Active()
	require.Equal(t, "fake-mini", id)
	require.EqualValues(t, 1, atomic.LoadInt32(&r.prov.listCalls))
}

func TestMenuLookupFailurePreservesProviderAndPausesQueue(t *testing.T) {
	r := newTestApp(t)
	r.reg.Register(&fakeProvider{slug: "bad", listErr: errors.New("catalog offline")})
	_, cmd := r.app.handleProviderCommand([]string{"bad"})
	require.NotNil(t, cmd)
	r.app.queueInput("for bad provider")
	newDrainPump(t, r.app, cmd).RunUntil(2*time.Second, func() bool { return !r.app.streaming })
	require.True(t, r.app.queuePaused)
	require.Len(t, r.app.queuedInputs, 1)
	p, id := r.reg.Active()
	require.Equal(t, "fake", p.Slug())
	require.Equal(t, "fake-model", id)
	convContains(t, r.app, "catalog offline")
}

func TestMenuKeySaveHonorsEnvironment(t *testing.T) {
	r := newTestApp(t)
	t.Setenv("PACKETCODE_SECOND_API_KEY", "synthetic-inherited")
	r.app.deps.Factories = FactoryMap{"second": func(k string) provider.Provider { return setupProvider{slug: "second", key: k} }}
	r.reg.Register(r.app.deps.Factories["second"]("synthetic-inherited"))
	r.app.openProviderKeyPrompt("second")
	r.app.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("synthetic-fallback")})
	_, validate := r.app.updateInner(routeKey(t, r.app, "enter")())
	require.NotNil(t, validate)
	r.app.Update(validate())
	p, _ := r.reg.Get("second")
	require.Equal(t, "synthetic-inherited", p.(setupProvider).key)
	require.Equal(t, "synthetic-fallback", r.cfg.Providers["second"].APIKey)
	convContains(t, r.app, "Still using PACKETCODE_SECOND_API_KEY")
	require.NotContains(t, convText(r.app), "synthetic-")
}

func TestMenuSetupUsesEnvironmentWithoutSavingSecret(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("PACKETCODE_FOO_API_KEY", "synthetic-inherited")
	var out bytes.Buffer
	cfg := config.Default()
	got, err := RunSetup(strings.NewReader("1\n1\n"), &out, cfg, FactoryMap{"foo": func(k string) provider.Provider {
		require.Equal(t, "synthetic-inherited", k)
		return setupProvider{slug: "foo", key: k, models: []provider.Model{{ID: "picked"}}}
	}})
	require.NoError(t, err)
	require.Equal(t, "picked", got.Model)
	path, err := config.ConfigPath()
	require.NoError(t, err)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(data), "synthetic-inherited")
	require.NotContains(t, out.String(), "synthetic-inherited")
}

func TestMenuIdleCtrlCClosesOnlyCurrentView(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	a.input.SetValue("draft")
	a.agentView.Show(nil)
	a.jobsPanel.Show(fakeJobsSnapForTest(), nil)
	cancel := func() { _, cmd := a.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC}); require.Nil(t, cmd) }
	cancel()
	require.False(t, a.jobsPanel.Visible())
	require.True(t, a.agentView.Visible())
	cancel()
	require.False(t, a.agentView.Visible())
	a.workflowView.Show(nil)
	cancel()
	require.False(t, a.workflowView.Visible())
	require.Equal(t, "draft", a.input.Value())
}

func TestTranscriptSearchAcceptsBatchedTypingButIgnoresPaste(t *testing.T) {
	a := newTestApp(t).app
	a.resize(80, 24)
	a.jobsPanel.Show(fakeJobsSnapForTest(), nil)
	query := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/needle"), Paste: true}
	a.handleKey(query)
	require.NotContains(t, a.jobsPanel.View(), "/needle")
	query.Paste = false
	a.handleKey(query)
	require.Contains(t, a.jobsPanel.View(), "/needle")
}

func TestMenuLiteralShortcutsDoNotOpenOrCloseModals(t *testing.T) {
	r := newTestApp(t)
	for _, word := range []string{"ctrl+p", "ctrl+c", "left", "up", "esc", "enter"} {
		r.app.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(word)})
		require.False(t, r.app.picker.Visible())
		require.Contains(t, r.app.input.Value(), word)
	}
}

func TestMenuDoesNotAdvertiseUnknownPriceAsFree(t *testing.T) {
	for slug, detail := range map[string]string{"gateway": "price unknown", "codex": "ChatGPT plan", "ollama": "Ollama"} {
		rows := modelItems([]provider.Model{{ID: "example"}}, "", &fakeProvider{slug: slug})
		require.Contains(t, rows[0].Detail, detail)
		require.NotContains(t, rows[0].Detail, "free")
	}
}

func TestMenuOptionalCredentialMatchesRuntime(t *testing.T) {
	r := newTestApp(t)
	optional := false
	r.cfg.Providers["gateway"] = config.ProviderConfig{Type: "openai_compatible", APIKeyRequired: &optional, APIKeyEnv: "TEST_GATEWAY_API_KEY"}
	t.Setenv("TEST_GATEWAY_API_KEY", "synthetic-gateway")
	rows := providerItems([]provider.Provider{&fakeProvider{slug: "gateway"}}, r.cfg, "")
	require.Contains(t, rows[0].Detail, "TEST_GATEWAY_API_KEY")
	require.NotContains(t, rows[0].Detail, "synthetic-gateway")
	r.app.deps.Factories = FactoryMap{"gateway": func(k string) provider.Provider {
		return setupProvider{slug: "gateway", key: k}
	}}
	r.app.openProviderKeyPrompt("gateway")
	require.True(t, r.app.prompt.Visible())
	_, err := RunSetup(strings.NewReader("1\n1\n"), &bytes.Buffer{}, r.cfg, FactoryMap{"gateway": func(key string) provider.Provider {
		require.Equal(t, "synthetic-gateway", key)
		return setupProvider{slug: "gateway", key: key, models: []provider.Model{{ID: "m"}}}
	}})
	require.NoError(t, err)
	require.Empty(t, r.cfg.Providers["gateway"].APIKey)
}

func TestMenuKeyPromptRejectsLateSubmitAfterReopen(t *testing.T) {
	r := newTestApp(t)
	calls := 0
	r.app.deps.Factories = FactoryMap{"second": func(k string) provider.Provider { calls++; return setupProvider{slug: "second", key: k} }}
	r.app.openProviderKeyPrompt("second")
	r.app.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("stale-key")})
	late := routeKey(t, r.app, "enter")
	cancel := routeKey(t, r.app, "esc")
	r.app.openProviderKeyPrompt("second")
	resolveCmd(t, r.app, cancel)
	require.True(t, r.app.prompt.Visible())
	resolveCmd(t, r.app, late)
	require.Zero(t, calls)
	require.Nil(t, r.app.keyValidation)
}

func TestMenuEffortDoesNotSaveUnrelatedOverrides(t *testing.T) {
	r := newTestApp(t)
	p := &effortProvider{fakeProvider: r.prov}
	r.reg.Register(p)
	r.cfg.Behavior.TrustMode = true
	r.app.handleEffortCommand([]string{"ultra"})
	stored, err := config.Load()
	require.NoError(t, err)
	require.False(t, stored.Behavior.TrustMode)
	require.Equal(t, "ultra", stored.Providers["fake"].ReasoningEffort)
	require.True(t, r.cfg.Behavior.TrustMode)
}

func TestMenuSpawnUsesSelectedProvidersLastModel(t *testing.T) {
	r := newTestApp(t)
	mgr := wireJobsManagerForSlashTest(t, r)
	t.Cleanup(func() { require.NoError(t, mgr.Shutdown(testwait.Timeout(2*time.Second))) })
	r.reg.SetCachedModels("fake", r.prov.models)
	r.app.handleModelCommand([]string{"fake-mini"})
	// Both catalogues expose "fake-model". A misplaced fallback will
	// therefore enqueue a valid, but unintended, job rather than fail.
	r.cfg.Providers["second"] = config.ProviderConfig{DefaultModel: "fake-model"}
	r.reg.Register(&fakeProvider{slug: "second", models: r.prov.models})
	r.app.handleProviderCommand([]string{"second"})
	r.app.handleSpawnCommand([]string{"--provider", "fake", "inspect"})
	jobs := mgr.List()
	require.Len(t, jobs, 1, convText(r.app))
	require.Equal(t, "fake-mini", jobs[0].Model)
	require.Equal(t, "fake", jobs[0].Provider)
	active, model := r.reg.Active()
	require.Equal(t, "second", active.Slug())
	require.Equal(t, "fake-model", model)
}
