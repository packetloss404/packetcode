package ollama

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/packetcode/packetcode/internal/provider"
)

// This file adds the model-management surface a local-first coding agent needs
// beyond chat: pulling models with progress, seeing what's loaded and whether
// it's on the GPU, and warming a model so the first turn isn't a cold reload.

// keepAlive resolves the effective keep_alive: the user's config value, else
// the 30-minute default.
func (p *Provider) keepAlive() string {
	if p.opts.KeepAlive != "" {
		return p.opts.KeepAlive
	}
	return defaultKeepAlive
}

// ---- Pull ---------------------------------------------------------------

// PullProgress is one frame of a model download. Total/Completed are populated
// only on layer-download frames; other frames carry just a Status phase marker
// ("pulling manifest", "verifying sha256 digest", "success"). Err is non-empty
// if the daemon reported an error mid-stream.
type PullProgress struct {
	Status    string
	Digest    string
	Total     int64
	Completed int64
	Err       string
}

// Percent returns the download percentage for the current layer, or 0 when the
// frame carries no size information.
func (pp PullProgress) Percent() int {
	if pp.Total > 0 && pp.Completed > 0 {
		return min(100, int(100*float64(min(pp.Completed, pp.Total))/float64(pp.Total)))
	}
	return 0
}

type pullFrame struct {
	Status    string `json:"status"`
	Digest    string `json:"digest"`
	Total     int64  `json:"total"`
	Completed int64  `json:"completed"`
	Error     string `json:"error"`
}

// PullModel downloads a model, streaming progress frames on the returned
// channel. The channel closes when the pull finishes, errors, or ctx is
// cancelled. Errors before the first byte are returned synchronously; a
// mid-stream daemon error arrives as a final frame with Err set.
func (p *Provider) PullModel(ctx context.Context, model string) (<-chan PullProgress, error) {
	reqBody, err := json.Marshal(map[string]any{"model": model, "stream": true})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/api/pull", bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.manage(req)
	if err != nil {
		p.invalidateMetadata(model)
		return nil, fmt.Errorf("pull %s: %w", model, err)
	}
	if resp.StatusCode/100 != 2 {
		message := provider.HTTPErrorMessage(resp)
		_ = resp.Body.Close()
		return nil, fmt.Errorf("pull %s: status %d: %s", model, resp.StatusCode, message)
	}

	ch := make(chan PullProgress, 8)
	go func() {
		defer close(ch)
		// The daemon may have installed a new manifest before the client
		// observed cancellation, a disconnect or an invalid frame.
		defer p.invalidateMetadata(model)
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		fail := func(message string) {
			select {
			case ch <- PullProgress{Err: message}:
			case <-ctx.Done():
			}
		}
		for scanner.Scan() {
			if ctx.Err() != nil {
				return
			}
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			var f pullFrame
			if err := json.Unmarshal(line, &f); err != nil || (f.Error == "" && strings.TrimSpace(f.Status) == "") {
				fail("invalid pull progress response")
				return
			}
			pp := PullProgress{Status: f.Status, Digest: f.Digest, Total: f.Total, Completed: f.Completed, Err: f.Error}
			select {
			case ch <- pp:
			case <-ctx.Done():
				return
			}
			if f.Error != "" || f.Status == "success" {
				return
			}
		}
		if ctx.Err() == nil {
			if scanner.Err() != nil {
				fail("error reading pull stream")
			} else {
				fail("pull stream ended without success")
			}
		}
	}()
	return ch, nil
}

// Model management stays on the configured daemon, even on a 307 or 308.
func (p *Provider) manage(req *http.Request) (*http.Response, error) {
	client := *p.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client.Do(req)
}

func (p *Provider) invalidateMetadata(model string) {
	p.mu.Lock()
	// A background download must not erase the active model's known
	// context or tool support when it changes an unrelated tag.
	for id := range p.metaCache {
		if SameModel(id, model) {
			delete(p.metaCache, id)
		}
	}
	p.metaVersion++
	p.mu.Unlock()
}

// HostLabel excludes URL credentials, paths and query strings.
func (p *Provider) HostLabel() string {
	u, err := url.Parse(p.baseURL)
	if err != nil || u.Host == "" {
		return "configured Ollama host"
	}
	return u.Host
}

// SameModel handles Ollama's default registry, namespace and latest tag.
func SameModel(a, b string) bool {
	canonical := func(s string) string {
		s = strings.TrimPrefix(strings.ToLower(s), "registry.ollama.ai/")
		if !strings.Contains(s, "/") {
			s = "library/" + s
		}
		return strings.TrimSuffix(s, ":latest")
	}
	return canonical(a) == canonical(b)
}

// InspectRemoval resolves only an installed tag. Never guess between matches.
func (p *Provider) InspectRemoval(ctx context.Context, name string) (InstalledModel, error) {
	models, err := p.installedModels(ctx)
	if err != nil {
		return InstalledModel{}, err
	}
	var found InstalledModel
	for _, m := range models {
		if !SameModel(m.Name, name) {
			continue
		}
		if found.Name != "" || m.Name == "" || m.Digest == "" || m.Size < 0 {
			return InstalledModel{}, errors.New("cannot verify a unique installed tag and digest")
		}
		found = m
	}
	if found.Name == "" {
		return InstalledModel{}, errors.New("model is not installed on this Ollama host")
	}
	return found, nil
}

// RemoveModel rechecks the tag immediately before DELETE. Ollama accepts
// a model name, not a conditional digest, so never follow a changed tag.
func (p *Provider) RemoveModel(ctx context.Context, expected InstalledModel, check func() error) error {
	if check == nil {
		return errors.New("removal needs confirmation")
	}
	current, err := p.InspectRemoval(ctx, expected.Name)
	if err != nil {
		return err
	}
	if current != expected {
		p.invalidateMetadata(expected.Name)
		return errors.New("installed model changed, preview removal again")
	}
	body, err := json.Marshal(map[string]string{"model": current.Name})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, p.baseURL+"/api/delete", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := check(); err != nil {
		return err
	}
	defer p.invalidateMetadata(current.Name)
	resp, err := p.manage(req)
	if err != nil {
		return fmt.Errorf("removal outcome unknown, check /ollama models: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("remove: status %d: %s", resp.StatusCode, provider.HTTPErrorMessage(resp))
	}
	return nil
}

// ---- Loaded models (/api/ps) -------------------------------------------

// LoadedModel is a currently-resident model and how it's split across GPU/CPU.
type LoadedModel struct {
	Name     string
	Size     int64 // total resident bytes
	SizeVRAM int64 // bytes in GPU VRAM
}

// OnGPU reports whether any of the model is offloaded to the GPU.
func (m LoadedModel) OnGPU() bool { return m.SizeVRAM > 0 }

// FullyOnGPU reports whether the whole model fits in VRAM (no CPU offload).
// Partial offload is the top cause of unexpectedly slow local inference, so
// surfacing this to the user is valuable.
func (m LoadedModel) FullyOnGPU() bool { return m.Size > 0 && m.SizeVRAM >= m.Size }

type psResponse struct {
	Models []struct {
		Name     string `json:"name"`
		Model    string `json:"model"`
		Size     int64  `json:"size"`
		SizeVRAM int64  `json:"size_vram"`
	} `json:"models"`
}

// LoadedModels returns the models currently held in memory by the daemon.
func (p *Provider) LoadedModels(ctx context.Context) ([]LoadedModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/api/ps", nil)
	if err != nil {
		return nil, err
	}
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ollama ps: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		message := provider.HTTPErrorMessage(resp)
		return nil, fmt.Errorf("ollama ps: status %d: %s", resp.StatusCode, message)
	}
	var parsed psResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("decode ollama ps: %w", err)
	}
	out := make([]LoadedModel, 0, len(parsed.Models))
	for _, m := range parsed.Models {
		name := m.Name
		if name == "" {
			name = m.Model
		}
		out = append(out, LoadedModel{Name: name, Size: m.Size, SizeVRAM: m.SizeVRAM})
	}
	return out, nil
}

// ---- Warmup -------------------------------------------------------------

// Warmup loads a model into memory (with the configured keep_alive) without
// generating anything, so the first real turn doesn't pay a cold-start reload.
// A bodyless /api/generate returns as soon as the model is resident.
func (p *Provider) Warmup(ctx context.Context, model string) error {
	reqBody, err := json.Marshal(map[string]any{"model": model, "keep_alive": p.keepAlive()})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/api/generate", bytes.NewReader(reqBody))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("warm up %s: %w", model, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		message := provider.HTTPErrorMessage(resp)
		return fmt.Errorf("warm up %s: status %d: %s", model, resp.StatusCode, message)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}
