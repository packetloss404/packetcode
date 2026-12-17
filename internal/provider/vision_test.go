package provider_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/anthropic"
	"github.com/packetcode/packetcode/internal/provider/codex"
	"github.com/packetcode/packetcode/internal/provider/gemini"
	"github.com/packetcode/packetcode/internal/provider/openai"
	"github.com/packetcode/packetcode/internal/provider/openaicompat"
)

// Generate two small, valid images without consulting the filesystem.
func visionFixtures(t *testing.T) []provider.Image {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 3, 2))
	picture.Set(0, 0, color.White)
	var first, second bytes.Buffer
	require.NoError(t, png.Encode(&first, picture))
	require.NoError(t, jpeg.Encode(&second, picture, nil))
	return []provider.Image{{MIMEType: "image/png", Data: first.Bytes()}, {MIMEType: "image/jpeg", Data: second.Bytes()}}
}

func visionRequest(model string, images []provider.Image) provider.ChatRequest {
	return provider.ChatRequest{
		Model: model, Stream: true,
		Messages: []provider.Message{
			{Role: provider.RoleUser, Content: "Compare the screenshots", Images: images, TransientID: 42},
			{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "call1", Name: "locate", Arguments: `{}`}}},
			{Role: provider.RoleTool, ToolCallID: "call1", Name: "locate", Content: "located"},
		},
	}
}

func TestVisionStaysOutOfPersistenceAndShadow(t *testing.T) {
	images := visionFixtures(t)
	req := visionRequest("gpt-4.1", images)
	encoded, err := json.Marshal(req)
	require.NoError(t, err)
	require.Contains(t, string(encoded), "Compare the screenshots")
	for _, forbidden := range []string{"Images", "image/png", "TransientID", "42", images[0].DataURL()} {
		require.NotContains(t, string(encoded), forbidden)
	}
	encoded, err = json.Marshal(images)
	require.NoError(t, err)
	require.JSONEq(t, `[{},{}]`, string(encoded))
	require.NotContains(t, fmt.Sprintf("%+v %#v", req, req), "image/png")
	_, err = openaicompat.MarshalChatRequest(req)
	require.ErrorIs(t, err, provider.ErrUnsupportedImages)
}

func TestVisionTransportAndCountParity(t *testing.T) {
	images := visionFixtures(t)
	auth := filepath.Join(t.TempDir(), "auth.json")
	require.NoError(t, os.WriteFile(auth, []byte(`{"auth_mode":"chatgpt","tokens":{"access_token":"fake","account_id":"test-account"}}`), 0600))
	cache := filepath.Join(filepath.Dir(auth), "models_cache.json")
	require.NoError(t, os.WriteFile(cache, []byte(`{"models":[{"slug":"demo","input_modalities":["text","image"]}]}`), 0600))
	const completed = `data: {"type":"response.completed","response":{}}`
	for _, tc := range []struct {
		model, endpoint, event, field string
		build                         func(string) provider.Provider
	}{
		{"demo", "/responses", completed, "input", func(base string) provider.Provider { return codex.NewWithBaseURL(auth, base) }},
		{"gpt-5.6-sol", "/responses", completed, "input", func(base string) provider.Provider { return openai.NewWithBaseURL(base, "fake") }},
		{"gpt-4.1", "/chat/completions", `data: [DONE]`, "messages", func(base string) provider.Provider { return openai.NewWithBaseURL(base, "fake") }},
		{"claude-opus-4-8", "/messages", `data: {"type":"message_stop"}`, "messages", func(base string) provider.Provider { return anthropic.NewWithBaseURL(base, "fake") }},
		{"gemini-2.5-pro", "/models/gemini-2.5-pro:streamGenerateContent", `data: {"candidates":[{"finishReason":"STOP"}]}`, "contents", func(base string) provider.Provider { return gemini.NewWithBaseURL(base, "fake") }},
	} {
		t.Run(tc.model, func(t *testing.T) {
			bodies := make(chan map[string]any, 2)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				var payload map[string]any
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
				if wrapped, ok := payload["generateContentRequest"].(map[string]any); ok {
					payload = wrapped
				}
				select {
				case bodies <- payload:
				default:
					t.Error("unexpected extra request")
				}
				if r.URL.Path != tc.endpoint {
					_, _ = io.WriteString(w, `{"input_tokens":123,"totalTokens":123}`)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.event+"\n\n")
			}))
			defer srv.Close()
			p := tc.build(srv.URL)
			require.True(t, provider.SupportsVision(p, tc.model))
			require.False(t, provider.SupportsVision(p, tc.model+"-unverified"))
			req := visionRequest(tc.model, images)
			var counted map[string]any
			if counter, ok := p.(provider.InputTokenCounter); ok && counter.SupportsInputTokenCount(tc.model) {
				n, err := counter.CountInputTokens(t.Context(), req)
				require.NoError(t, err)
				require.Equal(t, 123, n)
				counted = <-bodies
			}
			stream, err := p.ChatCompletion(t.Context(), req)
			require.NoError(t, err)
			var done bool
			for ev := range stream {
				require.NoError(t, ev.Error)
				done = done || ev.Type == provider.EventDone
			}
			require.True(t, done)
			sent := <-bodies
			if counted != nil {
				require.Equal(t, counted[tc.field], sent[tc.field])
			}
			messages := sent[tc.field].([]any)
			require.Len(t, messages, 3)
			first := messages[0].(map[string]any)
			require.Equal(t, "user", first["role"])
			content := first["content"]
			if tc.field == "contents" {
				content = first["parts"]
			}
			parts := content.([]any)
			require.Len(t, parts, 3)
			for i, img := range images {
				blob := base64.StdEncoding.EncodeToString(img.Data)
				url := "data:" + img.MIMEType + ";base64," + blob
				switch tc.endpoint {
				case "/responses":
					require.Equal(t, map[string]any{"type": "input_image", "image_url": url}, parts[i+1])
				case "/chat/completions":
					require.Equal(t, map[string]any{"type": "image_url", "image_url": map[string]any{"url": url}}, parts[i+1])
				case "/messages":
					require.Equal(t, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": img.MIMEType, "data": blob}}, parts[i])
				default:
					require.Equal(t, map[string]any{"inlineData": map[string]any{"mimeType": img.MIMEType, "data": blob}}, parts[i])
				}
			}
			wire, err := json.Marshal(sent)
			require.NoError(t, err)
			require.Contains(t, string(wire), "Compare the screenshots")
			require.Contains(t, string(wire), "located")
			require.NotContains(t, string(wire), "TransientID")
		})
	}
}

func TestVisionCatalogRefresh(t *testing.T) {
	auth := filepath.Join(t.TempDir(), "auth.json")
	p := codex.New(auth)
	require.False(t, provider.SupportsVision(p, codex.DefaultModel))
	cache := filepath.Join(filepath.Dir(auth), "models_cache.json")
	for _, vision := range []bool{true, false} {
		modalities := `["text"]`
		if vision {
			modalities = `["text","image"]`
		}
		require.NoError(t, os.WriteFile(cache, []byte(`{"models":[{"slug":"demo","input_modalities":`+modalities+`}]}`), 0600))
		list, err := p.ListModels(t.Context())
		require.NoError(t, err)
		require.Len(t, list, 1)
		require.Equal(t, vision, list[0].Catalog.Vision)
		require.Equal(t, vision, provider.SupportsVision(p, "demo"))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[
			{"id":"claude-opus-4-8","capabilities":{"image_input":{"supported":false}}},
			{"id":"new-model","capabilities":{"image_input":{"supported":true}}},
			{"id":"text-only","display_name":"Claude Vision"}
		]}`)
	}))
	defer srv.Close()
	claude := anthropic.NewWithBaseURL(srv.URL, "fake")
	require.True(t, provider.SupportsVision(claude, "claude-opus-4-8"))
	list, err := claude.ListModels(t.Context())
	require.NoError(t, err)
	require.Len(t, list, 3)
	for _, m := range list {
		require.Equal(t, m.ID == "new-model", m.Catalog.Vision)
		require.Equal(t, m.Catalog.Vision, provider.SupportsVision(claude, m.ID))
	}
}

func TestVisionBadAttachmentsNeverReachTransport(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected outbound request")
		w.WriteHeader(400)
	}))
	defer server.Close()
	p := openai.NewWithBaseURL(server.URL, "fake")
	images := visionFixtures(t)
	var wide bytes.Buffer
	require.NoError(t, png.Encode(&wide, image.NewGray(image.Rect(0, 0, provider.MaxImageDimension+1, 1))))
	req := visionRequest("gpt-4.1", images)
	_, err := openaicompat.NewClient(server.URL, "fake").ChatCompletion(t.Context(), req)
	require.ErrorIs(t, err, provider.ErrUnsupportedImages)
	for _, tc := range []struct {
		name   string
		change func(*provider.ChatRequest)
	}{
		{"unsupported", func(r *provider.ChatRequest) { r.Model = "gpt-5.6-sol-unverified" }},
		{"assistant", func(r *provider.ChatRequest) { r.Messages[0].Role = provider.RoleAssistant }},
		{"mismatch", func(r *provider.ChatRequest) { r.Messages[0].Images[0].MIMEType = "image/jpeg" }},
		{"empty", func(r *provider.ChatRequest) { r.Messages[0].Images[0].Data = nil }},
		{"dimensions", func(r *provider.ChatRequest) { r.Messages[0].Images[0].Data = wide.Bytes() }},
		{"truncated", func(r *provider.ChatRequest) { r.Messages[0].Images[0].Data = images[0].Data[:40] }},
		{"count", func(r *provider.ChatRequest) { r.Messages[0].Images = append(images, images[0], images[0], images[0]) }},
		{"size", func(r *provider.ChatRequest) { r.Messages[0].Images[1].Data = make([]byte, provider.MaxImageBytes) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := visionRequest("gpt-5.6-sol", visionFixtures(t))
			tc.change(&req)
			_, err := p.ChatCompletion(t.Context(), req)
			require.Error(t, err)
			_, err = p.CountInputTokens(t.Context(), req)
			require.ErrorIs(t, err, provider.ErrTokenCountUnavailable)
		})
	}
}

func TestVisionClaudeEstimatesPixelsInsteadOfBase64(t *testing.T) {
	// This valid uncompressed PNG would exhaust a 200k-token window if the
	// base64 upload were erroneously estimated as ordinary text.
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	require.NoError(t, enc.Encode(&buf, image.NewGray(image.Rect(0, 0, 1024, 1024))))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MaxTokens int `json:"max_tokens"`
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Greater(t, body.MaxTokens, 0)
		_, _ = io.WriteString(w, "data: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()
	claude := anthropic.NewWithBaseURL(srv.URL, "fake")
	req := visionRequest("claude-haiku-4-5", []provider.Image{{MIMEType: "image/png", Data: buf.Bytes()}})
	stream, err := claude.ChatCompletion(t.Context(), req)
	require.NoError(t, err)
	for ev := range stream {
		require.NoError(t, ev.Error)
	}
}

func TestVisionReflectedBodyOmitted(t *testing.T) {
	images := visionFixtures(t)
	fragment := strings.Split(images[0].DataURL(), ",")[1][:24]
	for _, mode := range []string{"http", "stream"} {
		t.Run(mode, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if mode == "http" {
					http.Error(w, fragment, 400)
					return
				}
				_, _ = fmt.Fprintf(w, "data: {\"type\":\"error\",\"message\":%q}\n\n", fragment)
			}))
			defer server.Close()
			p := openai.NewWithBaseURL(server.URL, "fake")
			stream, err := p.ChatCompletion(t.Context(), visionRequest("gpt-5.6-sol", images))
			if mode == "stream" {
				require.NoError(t, err)
				for ev := range stream {
					if ev.Error != nil {
						err = ev.Error
					}
				}
			}
			require.Error(t, err)
			require.NotContains(t, err.Error(), fragment)
			require.Contains(t, err.Error(), "withheld")
		})
	}
}
