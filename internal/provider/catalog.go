package provider

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// Only metadata is accepted from models.dev. It cannot add a selectable
// model, change a destination, enable image support or grant tool access.
const (
	catalogURL      = "https://models.dev/api.json"
	snapshotDate    = "2026-12-16"
	maxCatalogBytes = 16 << 20
)

// Trimmed projection of the API response, licensed under models.dev.LICENSE.
//
//go:embed models.dev.json
var embeddedCatalog []byte

var catalogVendors = map[string]string{
	"openai": "openai", "anthropic": "anthropic", "gemini": "google",
	"grok": "xai", "mistral": "mistral", "minimax": "minimax", "deepseek": "deepseek",
}

// HasCatalogMetadata reports which native adapters support model overrides.
func HasCatalogMetadata(slug string) bool {
	_, ok := catalogVendors[slug]
	return ok
}

type rateSet struct {
	Input  float64  `json:"input"`
	Output float64  `json:"output"`
	Read   *float64 `json:"cache_read,omitempty"`
	Write  *float64 `json:"cache_write,omitempty"`
}

func validRate(n float64) bool {
	return n > 0 && n <= 1e5 && !math.IsNaN(n)
}

func (r rateSet) valid() bool {
	return validRate(r.Input) && validRate(r.Output) &&
		(r.Read == nil || *r.Read == 0 || validRate(*r.Read)) &&
		(r.Write == nil || *r.Write == 0 || validRate(*r.Write))
}

type contextTier struct {
	rateSet
	Tier struct {
		Type string `json:"type"`
		Size int    `json:"size"`
	} `json:"tier"`
}

type catalogEntry struct {
	ID       string `json:"id"`
	ToolCall *bool  `json:"tool_call"`
	Limit    struct {
		Context int `json:"context"`
	} `json:"limit"`
	Modalities struct {
		Input  []string `json:"input"`
		Output []string `json:"output"`
	} `json:"modalities"`
	Cost struct {
		rateSet
		Tiers []contextTier `json:"tiers"`
		// Older exports set this even for thresholds other than 200k.
		// Never guess a billing boundary when the explicit tier is missing.
		Legacy json.RawMessage `json:"context_over_200k"`
	} `json:"cost"`
}

type modelCatalog struct {
	models map[string]map[string]catalogEntry
	count  int
	loaded time.Time
}

var errInvalidCatalog = errors.New("invalid or incomplete models.dev catalog")

func parseCatalog(data []byte) (*modelCatalog, error) {
	var root map[string]json.RawMessage
	if json.Unmarshal(data, &root) != nil {
		return nil, errInvalidCatalog
	}
	c := &modelCatalog{models: make(map[string]map[string]catalogEntry)}
	for slug, vendor := range catalogVendors {
		var section struct {
			ID     string                  `json:"id"`
			Models map[string]catalogEntry `json:"models"`
		}
		if json.Unmarshal(root[vendor], &section) != nil || section.ID != vendor || len(section.Models) > 4096 {
			return nil, errInvalidCatalog
		}
		rows := make(map[string]catalogEntry)
		for id, row := range section.Models {
			if !slices.Contains(row.Modalities.Input, "text") || !slices.Equal(row.Modalities.Output, []string{"text"}) ||
				strings.Contains(id, "embed") || (row.Cost.Input == 0 && row.Cost.Output == 0) {
				continue
			}
			if id != row.ID || id == "" || len(id) > 256 || row.Limit.Context < 128 || row.Limit.Context > 100_000_000 ||
				!row.Cost.valid() || row.ToolCall == nil || len(row.Cost.Tiers) > 16 ||
				(len(row.Cost.Legacy) > 0 && len(row.Cost.Tiers) == 0) {
				return nil, errInvalidCatalog
			}
			last := 0
			for _, tier := range row.Cost.Tiers {
				if tier.Tier.Type != "context" || tier.Tier.Size <= last || tier.Tier.Size >= row.Limit.Context || !tier.valid() {
					return nil, errInvalidCatalog
				}
				last = tier.Tier.Size
			}
			row.Cost.Legacy = nil
			rows[id] = row
		}
		if len(rows) == 0 {
			return nil, errInvalidCatalog
		}
		c.models[slug] = rows
		c.count += len(rows)
	}
	return c, nil
}

var snapshot, _ = parseCatalog(embeddedCatalog)
var liveCatalog atomic.Pointer[modelCatalog]
var refreshing atomic.Bool

func CatalogStatus() string {
	info := "models.dev snapshot unavailable"
	if snapshot != nil {
		info = fmt.Sprintf("models.dev snapshot %s (%d models)", snapshotDate, snapshot.count)
	}
	if live := liveCatalog.Load(); live != nil {
		info += fmt.Sprintf(" · refreshed %s (%d models)", live.loaded.Format(time.RFC3339), live.count)
	}
	return info
}

// RefreshCatalog is only called on an explicit request. Never forward
// credentials, send the list of enabled models, or follow redirects.
func RefreshCatalog(ctx context.Context) (int, error) {
	if !refreshing.CompareAndSwap(false, true) {
		return 0, errors.New("catalog refresh already in progress")
	}
	defer refreshing.Store(false)
	return refreshCatalog(ctx, catalogURL)
}

func refreshCatalog(ctx context.Context, endpoint string) (int, error) {
	transport := &http.Transport{MaxResponseHeaderBytes: 64 << 10}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport:     transport,
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, errInvalidCatalog
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, errors.New("models.dev catalog request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("models.dev returned HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxCatalogBytes {
		return 0, errors.New("models.dev catalog over 16 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogBytes+1))
	if err != nil || len(data) > maxCatalogBytes {
		return 0, errors.New("models.dev catalog unreadable or over 16 MiB")
	}
	c, err := parseCatalog(data)
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	c.loaded = time.Now().UTC()
	liveCatalog.Store(c)
	return c.count, nil
}

// ModelOverride is scoped to one built-in provider instance.
type ModelOverride struct {
	ID            string
	ContextWindow int
	SupportsTools *bool
	InputPer1M    float64
	OutputPer1M   float64
}

// CatalogMetadata opts a native adapter into exact-ID enrichment. A custom
// gateway using a familiar slug must never inherit a vendor's prices.
type CatalogMetadata struct {
	overrides map[string]ModelOverride
}

type catalogProvider interface{ metadata() *CatalogMetadata }

func (m *CatalogMetadata) metadata() *CatalogMetadata { return m }

// SetModelOverrides is called once at construction, before registration.
func SetModelOverrides(p Provider, entries []ModelOverride) {
	builtin, ok := p.(catalogProvider)
	if !ok {
		return
	}
	overrides := make(map[string]ModelOverride, len(entries))
	for _, entry := range entries {
		if entry.SupportsTools != nil {
			enabled := *entry.SupportsTools
			entry.SupportsTools = &enabled
		}
		overrides[entry.ID] = entry
	}
	builtin.metadata().overrides = overrides
}

func (r *Registry) InvalidateCatalogModels() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for slug, p := range r.providers {
		if _, ok := p.(catalogProvider); ok {
			delete(r.cachedModels, slug)
			r.modelVersions[slug]++
		}
	}
}

func lookupCatalog(slug, id string) (catalogEntry, string) {
	if c := liveCatalog.Load(); c != nil {
		if entry, ok := c.models[slug][id]; ok {
			return entry, "models.dev/live"
		}
	}
	if snapshot != nil {
		if entry, ok := snapshot.models[slug][id]; ok {
			return entry, "models.dev/snapshot"
		}
	}
	return catalogEntry{}, ""
}

func (m *CatalogMetadata) CatalogPricing(slug, id string, in, out float64) (float64, float64) {
	if o := m.overrides[id]; validRate(o.InputPer1M) && validRate(o.OutputPer1M) {
		return o.InputPer1M, o.OutputPer1M
	}
	if row, source := lookupCatalog(slug, id); source != "" {
		return row.Cost.Input, row.Cost.Output
	}
	return in, out
}

func (m *CatalogMetadata) CatalogWindow(slug, id string, fallback, discovered int) int {
	if w := m.overrides[id].ContextWindow; w > 0 {
		if discovered > 0 {
			return min(w, discovered)
		}
		return w
	}
	if discovered > 0 {
		return discovered
	}
	if row, source := lookupCatalog(slug, id); source != "" {
		return row.Limit.Context
	}
	return fallback
}

func (m *CatalogMetadata) CatalogTools(slug, id string, allowed bool) bool {
	if !allowed {
		return false
	}
	if v := m.overrides[id].SupportsTools; v != nil && !*v {
		return false
	}
	row, _ := lookupCatalog(slug, id)
	return row.ToolCall == nil || *row.ToolCall
}
