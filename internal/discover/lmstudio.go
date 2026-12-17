// Package discover probes explicitly enabled local model servers.
package discover

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/openaicompat"
)

const (
	LMStudioSlug = "lmstudio"
	lmOrigin     = "http://127.0.0.1:"
	probeTimeout = 750 * time.Millisecond
	maxBody      = 1 << 20
)

var (
	_          provider.Provider          = (*LMStudioProvider)(nil)
	_          provider.LocalModelCatalog = (*LMStudioProvider)(nil)
	errNoLLM                              = errors.New("LM Studio has no usable loaded LLM. Load a model and retry")
	errCatalog                            = errors.New("invalid LM Studio model metadata. Check the native /api/v1/models endpoint")
)

// LMStudioProvider holds the latest successful native catalog. The OpenAI
// /v1/models endpoint can include unloaded models and lacks instance limits.
type LMStudioProvider struct {
	client      *openaicompat.Client
	metadataURL string
	mu          sync.RWMutex
	instances   []instance
	version     uint64
}

type instance struct {
	provider.Model
	key string
}

// LMStudio only probes the default IPv4 loopback address. The caller is
// responsible for opt-in and for preserving explicitly configured providers.
func LMStudio(ctx context.Context) (*LMStudioProvider, error) {
	return LMStudioAt(ctx, lmOrigin+"1234")
}

// LMStudioAt allows isolated tests to use another loopback port. Keep the
// origin fixed for both metadata and inference, including across redirects.
func LMStudioAt(ctx context.Context, origin string) (*LMStudioProvider, error) {
	rawPort, ok := strings.CutPrefix(origin, lmOrigin)
	port, err := strconv.ParseUint(rawPort, 10, 16)
	if !ok || err != nil || port == 0 || strconv.FormatUint(port, 10) != rawPort {
		return nil, errors.New("LM Studio discovery requires a numeric port on 127.0.0.1")
	}
	client := openaicompat.NewClient(origin+"/v1", "")
	client.RequireOfferedTools = true
	client.HTTPClient = &http.Client{
		Transport: &http.Transport{
			MaxResponseHeaderBytes: 32 << 10,
			IdleConnTimeout:        30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	p := &LMStudioProvider{client: client, metadataURL: origin + "/api/v1/models"}
	if _, err := p.ListModels(ctx); err != nil {
		client.HTTPClient.CloseIdleConnections()
		return nil, err
	}
	return p, nil
}

func (*LMStudioProvider) Name() string                      { return "LM Studio" }
func (*LMStudioProvider) Slug() string                      { return LMStudioSlug }
func (*LMStudioProvider) BrandColor() lipgloss.Color        { return "#9066EB" }
func (*LMStudioProvider) Pricing(string) (float64, float64) { return 0, 0 }
func (*LMStudioProvider) PricingSource() string             { return "local" }

// Discovery already verified keyless access. Ignore ambient keys, including
// when the generic registry asks to validate one before refreshing models.
func (*LMStudioProvider) ValidateKey(ctx context.Context, _ string) error { return ctx.Err() }

func (p *LMStudioProvider) DefaultModelID() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if len(p.instances) == 0 {
		return ""
	}
	return p.instances[0].ID
}

func (p *LMStudioProvider) lookup(id string) instance {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return find(p.instances, id)
}

func find(rows []instance, id string) instance {
	for _, row := range rows {
		if row.ID == id {
			return row
		}
	}
	return instance{}
}

func (p *LMStudioProvider) ValidateModel(id string) error {
	if p.lookup(id).ID == "" {
		return errors.New("unknown LM Studio instance. Choose a loaded model from /model")
	}
	return nil
}

func (p *LMStudioProvider) SupportsTools(id string) bool { return p.lookup(id).SupportsTools }
func (p *LMStudioProvider) ContextWindow(id string) int  { return p.lookup(id).ContextWindow }

func (p *LMStudioProvider) Models() []provider.Model {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return models(p.instances)
}

func models(rows []instance) []provider.Model {
	out := make([]provider.Model, len(rows))
	for i, row := range rows {
		out[i] = row.Model
	}
	return out
}

func (p *LMStudioProvider) ListModels(ctx context.Context) ([]provider.Model, error) {
	p.mu.Lock()
	p.version++
	version := p.version
	p.mu.Unlock()
	rows, err := p.probe(ctx)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if version == p.version {
		p.instances = rows
	}
	return models(rows), nil
}

func (p *LMStudioProvider) ChatCompletion(ctx context.Context, req provider.ChatRequest) (<-chan provider.StreamEvent, error) {
	selected := p.lookup(req.Model)
	if selected.ID == "" {
		return nil, errors.New("LM Studio requires a loaded instance from /model")
	}
	if !selected.SupportsTools && len(req.Tools) > 0 {
		return nil, errors.New("LM Studio instance does not report tool support")
	}
	// LM Studio can JIT-load a model if its instance expired. Recheck the
	// instance before sending any prompt or tool definitions. An alias can
	// also have been reassigned to a different model under the same name.
	rows, err := p.probe(ctx)
	if err != nil {
		return nil, err
	}
	if find(rows, selected.ID) != selected {
		return nil, errors.New("LM Studio instance changed or unloaded. Refresh /model before retrying")
	}
	return p.client.ChatCompletion(ctx, req)
}

func (p *LMStudioProvider) probe(ctx context.Context) ([]instance, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.metadataURL, nil)
	if err != nil {
		return nil, errCatalog
	}
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.HTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("LM Studio is unreachable. Start the local server and retry")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("LM Studio model discovery returned HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxBody {
		return nil, errCatalog
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || len(data) > maxBody {
		return nil, errCatalog
	}
	rows, err := parseInstances(data)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return rows, err
}

// https://lmstudio.ai/docs/developer/rest/list
type modelEntry struct {
	Type         string `json:"type"`
	Key          string `json:"key"`
	MaxContext   int    `json:"max_context_length"`
	Capabilities struct {
		TrainedForToolUse *bool `json:"trained_for_tool_use"`
	} `json:"capabilities"`
	Loaded []struct {
		ID     string `json:"id"`
		Config struct {
			ContextLength int `json:"context_length"`
		} `json:"config"`
	} `json:"loaded_instances"`
}

// Instance IDs may include publisher/model, a quantization suffix or a
// custom lms load --identifier. Only a single printable CLI token is usable.
var validID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+/@:#-]{0,255}$`)

func parseInstances(data []byte) ([]instance, error) {
	var catalog struct {
		Models []modelEntry `json:"models"`
	}
	if json.Unmarshal(data, &catalog) != nil || catalog.Models == nil || len(catalog.Models) > 4096 {
		return nil, errCatalog
	}
	var rows []instance
	seen := make(map[string]bool)
	for _, model := range catalog.Models {
		if model.Type != "llm" || !validID.MatchString(model.Key) {
			continue
		}
		for _, loaded := range model.Loaded {
			id := loaded.ID
			if !validID.MatchString(id) {
				continue
			}
			if seen[id] || len(seen) >= 4096 {
				return nil, errCatalog
			}
			seen[id] = true
			window := loaded.Config.ContextLength
			if window < 128 || window > 100_000_000 || model.MaxContext != 0 && window > model.MaxContext {
				continue
			}
			tools := model.Capabilities.TrainedForToolUse
			rows = append(rows, instance{key: model.Key, Model: provider.Model{
				ID: id, DisplayName: id, ContextWindow: window,
				SupportsTools: tools != nil && *tools,
				Catalog:       provider.CatalogInfo{ContextReported: true, ToolsReported: tools != nil},
			}})
		}
	}
	if len(rows) == 0 {
		return nil, errNoLLM
	}
	slices.SortFunc(rows, func(a, b instance) int { return cmp.Compare(a.ID, b.ID) })
	return rows, nil
}
