package provider

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
)

func TestHTTPErrorMessageDiscardsPartialCredentialOnReadFailure(t *testing.T) {
	body := io.MultiReader(strings.NewReader("bad credential fake-partial"), iotest.ErrReader(io.ErrUnexpectedEOF))
	got := HTTPErrorMessage(&http.Response{Body: io.NopCloser(body)})
	assert.Equal(t, "[incomplete provider error response]", got)
}

func TestHTTPErrorMessageCapsExpandedTextWithoutCredentials(t *testing.T) {
	body := "a" + strings.Repeat("\t", 20000) + "b"
	got := HTTPErrorMessage(&http.Response{Body: io.NopCloser(strings.NewReader(body))})
	assert.Equal(t, strings.TrimSpace(ErrorBodyTruncatedMarker), got)
}

func TestHTTPErrorMessage(t *testing.T) {
	for _, tt := range []struct{ header, credential, body, want string }{
		{"Authorization", "Bearer token123", `{"error":{"message":"bad token123\u001b[2J"}}`, "bad [redacted]"},
		{"X-Api-Key", "sample/key", `{"error":"refused sample%2Fkey"}`, "refused [redacted]"},
		{"X-Goog-Api-Key", "foo&bar", `{"detail":"invalid foo\u0026bar"}`, "invalid [redacted]"},
		{"X-Api-Key", "abc+def", " forbidden abc+def ", "forbidden [redacted]"},
		{"Authorization", "Bearer t", "token t not available", "token [redacted] not available"},
		{"Authorization", "Bearer e", strings.Repeat("e ", 20000), strings.TrimSpace(ErrorBodyTruncatedMarker)},
		{"X-Api-Key", "split-secret", strings.Repeat("x", int(MaxErrorBodyBytes)-3) + "split-secret", strings.TrimSpace(ErrorBodyTruncatedMarker)},
	} {
		req := &http.Request{Header: make(http.Header)}
		req.Header.Set(tt.header, tt.credential)
		response := &http.Response{Request: req, Body: io.NopCloser(strings.NewReader(tt.body))}
		assert.Equal(t, tt.want, HTTPErrorMessage(response))
	}
}

func TestReadErrorBodyMarksTruncation(t *testing.T) {
	body := strings.Repeat("x", int(MaxErrorBodyBytes)+1)

	got := string(ReadErrorBody(strings.NewReader(body)))

	assert.Len(t, got, int(MaxErrorBodyBytes)+len(ErrorBodyTruncatedMarker))
	assert.True(t, strings.HasPrefix(got, strings.Repeat("x", int(MaxErrorBodyBytes))))
	assert.True(t, strings.HasSuffix(got, ErrorBodyTruncatedMarker))
}
