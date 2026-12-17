package provider

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

// MaxErrorBodyBytes caps provider error responses that are surfaced in UI
// errors. Providers can return arbitrarily large bodies from proxies or local
// endpoints; the agent only needs the leading diagnostic text.
const MaxErrorBodyBytes int64 = 64 << 10

const ErrorBodyTruncatedMarker = "\n...[provider error body truncated]..."

func ReadErrorBody(r io.Reader) []byte {
	body, err := io.ReadAll(io.LimitReader(r, MaxErrorBodyBytes+1))
	if err != nil {
		// A broken response may end halfway through a reflected credential.
		return []byte("[incomplete provider error response]")
	}
	if int64(len(body)) <= MaxErrorBodyBytes {
		return body
	}
	out := make([]byte, 0, int(MaxErrorBodyBytes)+len(ErrorBodyTruncatedMarker))
	out = append(out, body[:int(MaxErrorBodyBytes)]...)
	out = append(out, ErrorBodyTruncatedMarker...)
	return out
}

// HTTPErrorMessage extracts a bounded diagnostic from an unsuccessful provider
// response. A gateway may echo the credential being validated, which can differ
// from the one stored in the provider configuration. Never return a partial
// diagnostic when the size limit could have split a credential.
func HTTPErrorMessage(resp *http.Response) string {
	if resp.Request != nil && resp.Request.Context().Value(imageRequestKey{}) == true {
		return "image request rejected (provider details withheld)"
	}
	body := ReadErrorBody(resp.Body)
	if int64(len(body)) > MaxErrorBodyBytes {
		return strings.TrimSpace(ErrorBodyTruncatedMarker)
	}
	return SanitizeDiagnostic(errorMessage(body), RequestCredentials(resp.Request)...)
}

// RequestCredentials binds output filtering to the key actually sent,
// including the replacement access token after a reactive refresh.
func RequestCredentials(req *http.Request) []string {
	var keys []string
	if req != nil {
		for name, values := range req.Header {
			for _, value := range values {
				if key := redact.HeaderValue(name, value); key != "" {
					keys = append(keys, key)
				}
			}
		}
	}
	return keys
}

// SanitizeDiagnostic cleans a complete error message before displaying it.
// Pass credentials from the failed request, including any sent in its body.
func SanitizeDiagnostic(message string, credentials ...string) string {
	message = terminaltext.Clean(message)
	if int64(len(message)) > MaxErrorBodyBytes {
		return strings.TrimSpace(ErrorBodyTruncatedMarker)
	}
	keys := make([]string, 0, len(credentials))
	for _, key := range credentials {
		keys = append(keys, strings.Trim(key, " \t"))
	}
	message = redact.New(keys...).Replace(message, "[redacted]")
	if int64(len(message)) > MaxErrorBodyBytes {
		return strings.TrimSpace(ErrorBodyTruncatedMarker)
	}
	return strings.TrimSpace(message)
}

func errorMessage(body []byte) string {
	var envelope struct {
		Error  json.RawMessage `json:"error"`
		Detail string          `json:"detail"`
	}
	if json.Unmarshal(body, &envelope) == nil {
		var nested struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(envelope.Error, &nested) == nil && nested.Message != "" {
			return nested.Message
		}
		var message string
		if json.Unmarshal(envelope.Error, &message) == nil && message != "" {
			return message
		}
		if envelope.Detail != "" {
			return envelope.Detail
		}
	}
	return string(body)
}
