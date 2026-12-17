package codex

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/packetcode/packetcode/internal/provider"
)

func writeAuth(t *testing.T, access string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	obj := map[string]any{
		"auth_mode": "chatgpt",
		"tokens": map[string]any{
			"access_token":  access,
			"refresh_token": "ref",
			"account_id":    "acct-1",
		},
	}
	raw, _ := json.MarshalIndent(obj, "", "  ")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write auth.json: %v", err)
	}
	return path
}

func TestIdentity(t *testing.T) {
	p := New("")
	if p.Slug() != "codex" || p.Name() == "" {
		t.Fatalf("identity wrong: slug=%q name=%q", p.Slug(), p.Name())
	}
}

func TestListModelsAndPricing(t *testing.T) {
	p := New(writeAuth(t, "tok"))
	models, err := p.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models) == 0 || models[0].ID != DefaultModel {
		t.Fatalf("expected default model first, got %+v", models)
	}
	in, out := p.Pricing("gpt-5-codex")
	if in != 0 || out != 0 {
		t.Fatalf("subscription pricing should be zero, got %v/%v", in, out)
	}
	if !p.SupportsTools("gpt-5-codex") {
		t.Fatal("codex models must support tools")
	}
}

func TestValidateKeyRequiresLogin(t *testing.T) {
	// Missing file → error.
	if err := New(filepath.Join(t.TempDir(), "missing.json")).ValidateKey(context.Background(), ""); err == nil {
		t.Fatal("expected error when auth.json is missing")
	}
	// Present login → ok.
	if err := New(writeAuth(t, "tok")).ValidateKey(context.Background(), ""); err != nil {
		t.Fatalf("expected valid login to pass, got %v", err)
	}
}

func TestChatCompletionEndToEnd(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		_, _ = io.WriteString(w, `data: {"type":"response.output_text.delta","delta":"hi"}

data: {"type":"response.completed","response":{"usage":{"input_tokens":3,"output_tokens":1}}}

`)
	}))
	defer srv.Close()

	p := NewWithBaseURL(writeAuth(t, "tok"), srv.URL)
	ch, err := p.ChatCompletion(context.Background(), provider.ChatRequest{
		Model:    "gpt-5-codex",
		Messages: []provider.Message{{Role: provider.RoleUser, Content: "hey"}},
	})
	if err != nil {
		t.Fatalf("ChatCompletion: %v", err)
	}
	var text string
	var done bool
	for ev := range ch {
		switch ev.Type {
		case provider.EventTextDelta:
			text += ev.TextDelta
		case provider.EventDone:
			done = true
		case provider.EventError:
			t.Fatalf("stream error: %v", ev.Error)
		}
	}
	if text != "hi" || !done {
		t.Fatalf("unexpected stream result: text=%q done=%v", text, done)
	}
}

func TestSummaryFor_OmitsForUnsupportedModel(t *testing.T) {
	p := New(writeAuth(t, "tok"))
	// Inject a catalog with a spark-like model that rejects the summary param.
	p.catalog = []cachedModel{
		{Slug: "gpt-5.5", SummarySupported: true},
		{Slug: "gpt-5.3-codex-spark", SummarySupported: false},
	}
	if got := p.summaryFor("gpt-5.5"); got != "auto" {
		t.Fatalf("gpt-5.5 summary = %q, want auto", got)
	}
	if got := p.summaryFor("gpt-5.3-codex-spark"); got != "" {
		t.Fatalf("spark summary = %q, want empty (omit to avoid 400)", got)
	}
	// Unknown model defaults to auto.
	if got := p.summaryFor("something-new"); got != "auto" {
		t.Fatalf("unknown summary = %q, want auto", got)
	}
}

func TestGenerationOptionsReplay(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Reasoning struct {
				Effort string `json:"effort"`
			} `json:"reasoning"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Reasoning.Effort != "ultra" {
			t.Errorf("unexpected effort %q: %v", body.Reasoning.Effort, err)
		}
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":3,\"output_tokens\":1}}}\n\n")
	}))
	defer srv.Close()
	p := NewWithBaseURL(writeAuth(t, "local-test"), srv.URL)
	req := provider.ChatRequest{Model: "gpt-5.6-sol", ReasoningEffort: "ultra", Messages: []provider.Message{{Role: provider.RoleUser, Content: "test"}}}
	stream, err := p.ChatCompletion(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	for ev := range stream {
		if ev.Error != nil {
			t.Fatal(ev.Error)
		}
	}
	req.ReasoningEffort = "unsupported"
	if _, err := p.ChatCompletion(t.Context(), req); err == nil || p.ReasoningEffort(req.Model) != "low" {
		t.Fatal("unsupported override was accepted or provider default changed")
	}
}

func TestReasoningEffortUsesAdvertisedOverrideAndReset(t *testing.T) {
	p := New(writeAuth(t, "tok"))
	if got, want := p.ReasoningEffort("gpt-5.6-sol"), "low"; got != want {
		t.Fatalf("default effort = %q, want %q", got, want)
	}
	if got := len(p.ReasoningEfforts("gpt-5.6-sol")); got != 6 {
		t.Fatalf("advertised efforts = %d, want 6", got)
	}
	if err := p.SetReasoningEffort("gpt-5.6-sol", "ultra"); err != nil {
		t.Fatalf("set ultra: %v", err)
	}
	if got, want := p.ReasoningEffort("gpt-5.6-sol"), "ultra"; got != want {
		t.Fatalf("overridden effort = %q, want %q", got, want)
	}
	if err := p.SetReasoningEffort("gpt-5.6-sol", "impossible"); err == nil {
		t.Fatal("unsupported effort should fail")
	}
	if err := p.SetReasoningEffort("gpt-5.6-sol", "default"); err != nil {
		t.Fatalf("reset effort: %v", err)
	}
	if got, want := p.ReasoningEffort("gpt-5.6-sol"), "low"; got != want {
		t.Fatalf("reset effort = %q, want %q", got, want)
	}
}

// writeModelsCache writes a models_cache.json next to authPath.
func writeModelsCache(t *testing.T, authPath, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(filepath.Dir(authPath), modelsCacheName), []byte(body), 0o600); err != nil {
		t.Fatalf("write models cache: %v", err)
	}
}

const hiddenModelCache = `{"models":[
	{"slug":"new-sol","visibility":"list","priority":1,"context_window":500000,"default_reasoning_level":"low",
	 "supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"ultra"}]},
	{"slug":"old-sol","visibility":"hide","priority":2,"context_window":300000,"default_reasoning_level":"low",
	 "supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"},{"effort":"high"}],
	 "supports_reasoning_summary_parameter":false,
	 "upgrade":{"model":"new-sol","migration_markdown":"Old Sol retires.","retirement_at":"2026-12-23T20:00:00Z"}}
]}`

// A model the backend hides ahead of retirement is still served, so a user
// who has it configured must keep its metadata; only the picker drops it.
func TestHiddenModelsKeepMetadataButLeaveThePicker(t *testing.T) {
	auth := writeAuth(t, "tok")
	writeModelsCache(t, auth, hiddenModelCache)
	p := New(auth)

	models, err := p.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models) != 1 || models[0].ID != "new-sol" {
		t.Fatalf("picker models = %+v, want only new-sol", models)
	}
	if !p.RecognizesModel("old-sol") || p.RecognizesModel("no-such-model") {
		t.Fatal("RecognizesModel should know hidden models and only catalogued ones")
	}
	if got := p.ContextWindow("old-sol"); got != 300_000 {
		t.Fatalf("hidden model context = %d, want 300000", got)
	}
	if got := p.ReasoningEffort("old-sol"); got != "low" {
		t.Fatalf("hidden model default effort = %q, want low", got)
	}
	if got := len(p.ReasoningEfforts("old-sol")); got != 3 {
		t.Fatalf("hidden model efforts = %d, want 3", got)
	}
	if got := p.summaryFor("old-sol"); got != "" {
		t.Fatalf("hidden model summary = %q, want omitted", got)
	}
	if err := p.SetReasoningEffort("old-sol", "high"); err != nil {
		t.Fatalf("/effort on hidden model: %v", err)
	}
	if got := p.ReasoningEffort("old-sol"); got != "high" {
		t.Fatalf("hidden model override = %q, want high", got)
	}
}

func TestModelNoticesReportRetirement(t *testing.T) {
	auth := writeAuth(t, "tok")
	writeModelsCache(t, auth, hiddenModelCache)
	p := New(auth)

	p.now = func() time.Time { return time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC) }
	notices := p.ModelNotices("old-sol")
	if len(notices) != 1 || !strings.Contains(notices[0], "retires on 2026-12-23") || !strings.Contains(notices[0], "/model new-sol") {
		t.Fatalf("pre-retirement notices = %q", notices)
	}
	p.now = func() time.Time { return time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC) }
	notices = p.ModelNotices("old-sol")
	if len(notices) != 1 || !strings.Contains(notices[0], "was retired on 2026-12-23") {
		t.Fatalf("post-retirement notices = %q", notices)
	}
	if notices := p.ModelNotices("new-sol"); len(notices) != 0 {
		t.Fatalf("current model should have no notices, got %q", notices)
	}
}

// The config's reasoning_effort is applied before the active model is known,
// so it must not be dropped when that model differs from any guess, and a
// model that cannot use it must say so instead of silently ignoring it.
func TestConfiguredReasoningEffortAppliesPerModel(t *testing.T) {
	auth := writeAuth(t, "tok")
	writeModelsCache(t, auth, hiddenModelCache)
	p := New(auth)
	p.SetConfiguredReasoningEffort(" Ultra ")

	if got := p.ReasoningEffort("new-sol"); got != "ultra" {
		t.Fatalf("supporting model effort = %q, want ultra", got)
	}
	if got := p.ReasoningEffort("old-sol"); got != "low" {
		t.Fatalf("non-supporting model effort = %q, want its default low", got)
	}
	notices := p.ModelNotices("old-sol")
	if len(notices) != 2 || !strings.Contains(notices[1], `"ultra" is not supported by old-sol; using "low"`) {
		t.Fatalf("old-sol notices = %q", notices)
	}
	// A model the cache does not list yet (stale cache) still gets a level
	// some catalogued model offers.
	if got := p.ReasoningEffort("brand-new"); got != "ultra" {
		t.Fatalf("uncatalogued model effort = %q, want ultra", got)
	}

	p.SetConfiguredReasoningEffort("hgih")
	if got := p.ReasoningEffort("brand-new"); got != defaultEffort {
		t.Fatalf("typo must not reach the backend, got %q", got)
	}
	if notices := p.ModelNotices("new-sol"); len(notices) != 1 || !strings.Contains(notices[0], `"hgih"`) {
		t.Fatalf("typo notices = %q", notices)
	}

	p.SetConfiguredReasoningEffort("default")
	if got := p.ReasoningEffort("new-sol"); got != "low" {
		t.Fatalf("cleared effort = %q, want default low", got)
	}
}

func TestSetReasoningEffortForUncataloguedModel(t *testing.T) {
	p := New(writeAuth(t, "tok"))
	if err := p.SetReasoningEffort("brand-new", "high"); err != nil {
		t.Fatalf("known level on uncatalogued model: %v", err)
	}
	if err := p.SetReasoningEffort("brand-new", "hgih"); err == nil {
		t.Fatal("a level no model offers should fail")
	}
}
