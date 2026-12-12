package openaicompat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateKeyRedactsEchoedCredential(t *testing.T) {
	const candidate = "fake+candidate/abc&xyz"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		message := "denied " + req.Header.Get("Authorization") + " " + url.QueryEscape(candidate) + "\x1b[2J"
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": message}})
	}))
	defer server.Close()

	err := NewClient(server.URL, "previous").ValidateKey(context.Background(), candidate+" ")
	require.Error(t, err)
	require.Contains(t, err.Error(), "status 401")
	require.Contains(t, err.Error(), "denied")
	require.NotContains(t, err.Error(), "candidate")
	require.NotContains(t, err.Error(), "\x1b")
}
