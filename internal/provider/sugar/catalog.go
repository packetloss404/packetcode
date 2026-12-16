package sugar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/packetcode/packetcode/internal/provider"
)

const maxCatalogBytes = 8 << 20

// ValidateBaseURL also applies to saved configuration and environment overrides.
// Device verification links have their own validation because they carry a query.
func ValidateBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || !strings.HasSuffix(u.Path, "/api/v1") {
		return errors.New("invalid Sugar API root")
	}
	host := strings.ToLower(u.Hostname())
	if u.Scheme == "https" || (u.Scheme == "http" && (host == "localhost" || host == "127.0.0.1" || host == "::1")) {
		return nil
	}
	return errors.New("the Sugar server must use HTTPS unless it is localhost")
}

// PrepareModel warms one provider instance on actual agent use. Status and
// context lookups stay local. Older services and outages use the legacy defaults.
func (p *Provider) PrepareModel(ctx context.Context, modelID string) {
	if ctx.Err() != nil || !publicModelID.MatchString(modelID) || p.endpointError != nil || p.client.APIKey == "" {
		return
	}
	p.catalogMu.Lock()
	if p.catalog != nil || time.Now().Before(p.catalogRetry) {
		p.catalogMu.Unlock()
		return
	}
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if done := p.catalogLoading; done != nil {
		p.catalogMu.Unlock()
		select {
		case <-done:
		case <-wait.Done():
		}
		return
	}
	p.catalogLoading = make(chan struct{})
	p.catalogMu.Unlock()
	_, err := p.ListModels(wait)
	p.catalogMu.Lock()
	if err != nil && ctx.Err() == nil {
		p.catalogRetry = time.Now().Add(time.Minute)
	}
	close(p.catalogLoading)
	p.catalogLoading = nil
	p.catalogMu.Unlock()
}

// IDs may be saved to config and logged. Reject ambiguous IDs instead of
// cleaning them and potentially selecting a different model.
var publicModelID = regexp.MustCompile(`^sugar/[A-Za-z0-9._:-]+(/[A-Za-z0-9._:-]+)*$`)

type modelRow struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Status       string `json:"status"`
	Context      int    `json:"context_window"`
	Capabilities struct {
		Tools     *bool `json:"tools"`
		Reasoning bool  `json:"reasoning"`
		Vision    bool  `json:"vision"`
		JSON      bool  `json:"json"`
	} `json:"capabilities"`
	Sugar struct {
		ModelType   string `json:"model_type"`
		Rank        int    `json:"rank"`
		Kind        string `json:"kind"`
		Featured    bool   `json:"featured"`
		Preview     bool   `json:"preview"`
		UseCase     string `json:"use_case"`
		Billing     string `json:"billing"`
		SupportsZDR bool   `json:"supports_zdr"`
		MaxOutput   int    `json:"max_output_tokens"`
	} `json:"sugar"`
}

func reflectsKey(s, key string) bool {
	return s == key || (len(key) >= 8 && strings.Contains(s, key))
}

func catalogLabel(s, key string) string {
	if len(s) > 320 || reflectsKey(s, key) || strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return ""
	}
	return strings.TrimSpace(s)
}

func (r modelRow) model(key string) provider.Model {
	m := enrich(provider.Model{ID: r.ID, DisplayName: r.ID})
	if name := catalogLabel(r.Name, key); name != "" {
		m.DisplayName = name
	}
	reported := r.Context > 0 && r.Context <= 100_000_000
	if reported {
		m.ContextWindow = r.Context
	}
	if r.Capabilities.Tools != nil {
		m.SupportsTools = *r.Capabilities.Tools
	}
	info := provider.CatalogInfo{
		Rank: r.Sugar.Rank, ContextReported: reported, ToolsReported: r.Capabilities.Tools != nil,
		Kind: "direct", Preview: r.Status == "preview" || r.Sugar.Preview,
		Featured: r.Sugar.Featured, UseCase: catalogLabel(r.Sugar.UseCase, key),
		SupportsZDR: r.Sugar.SupportsZDR, Reasoning: r.Capabilities.Reasoning,
		Vision: r.Capabilities.Vision, JSON: r.Capabilities.JSON,
	}
	if r.ID == DefaultModel {
		info.Kind = "conduit"
	} else if r.Sugar.Kind == "stable" {
		info.Kind = "stable"
	}
	switch r.Sugar.Billing {
	case "allowance", "allowance_first", "metered", "unpriced", "varies", "local":
		info.Billing = r.Sugar.Billing
	}
	if r.Sugar.MaxOutput > 0 && r.Sugar.MaxOutput <= m.ContextWindow {
		info.MaxOutputTokens = r.Sugar.MaxOutput
	}
	m.Catalog = info
	return m
}

// Validation can run against a candidate key. Never publish the candidate's
// inventory to the currently active provider, even if validation succeeds.
func (p *Provider) ValidateKey(ctx context.Context, apiKey string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := p.fetchModels(ctx, apiKey)
	return err
}

func (p *Provider) ListModels(ctx context.Context) ([]provider.Model, error) {
	p.catalogMu.Lock()
	p.catalogRequest++
	request := p.catalogRequest
	p.catalogMu.Unlock()

	models, err := p.fetchModels(ctx, p.client.APIKey)
	if err != nil {
		return nil, err
	}
	next := make(map[string]provider.Model, len(models))
	for _, m := range models {
		next[m.ID] = m
	}
	p.catalogMu.Lock()
	defer p.catalogMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if request == p.catalogRequest {
		p.catalog = next
	}
	return prioritizeConduit(models), nil
}

func (p *Provider) fetchModels(ctx context.Context, key string) ([]provider.Model, error) {
	if p.endpointError != nil {
		return nil, p.endpointError
	}
	if key == "" {
		return nil, errors.New("empty Sugar API key")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.client.BaseURL+"/models", nil)
	if err != nil {
		return nil, errors.New("invalid Sugar catalog URL")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := p.client.HTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("failed to fetch the Sugar catalog")
	}
	defer resp.Body.Close()
	// Avoid disclosing a reflected key in a setup error, picker or log.
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected HTTP %d from the Sugar catalog", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogBytes+1))
	if err != nil || len(data) > maxCatalogBytes {
		return nil, errors.New("unreadable or oversized Sugar catalog")
	}
	var result struct {
		Data []modelRow `json:"data"`
	}
	if json.Unmarshal(data, &result) != nil || result.Data == nil {
		return nil, errors.New("invalid Sugar catalog response")
	}
	out := make([]provider.Model, 0, len(result.Data))
	seen := make(map[string]bool, len(result.Data))
	for _, row := range result.Data {
		if row.Sugar.ModelType != "" && row.Sugar.ModelType != "chat" {
			continue
		}
		if len(row.ID) > 256 || !publicModelID.MatchString(row.ID) || reflectsKey(row.ID, key) || seen[row.ID] {
			return nil, errors.New("invalid or duplicate Sugar model ID")
		}
		seen[row.ID] = true
		out = append(out, row.model(key))
	}
	return out, nil
}
