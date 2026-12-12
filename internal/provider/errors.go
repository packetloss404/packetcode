package provider

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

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
	body := ReadErrorBody(resp.Body)
	if int64(len(body)) > MaxErrorBodyBytes {
		return strings.TrimSpace(ErrorBodyTruncatedMarker)
	}
	if req := resp.Request; req != nil {
		_, token, _ := strings.Cut(req.Header.Get("Authorization"), " ")
		return SanitizeDiagnostic(errorMessage(body), token, req.Header.Get("X-Api-Key"), req.Header.Get("X-Goog-Api-Key"))
	}
	return SanitizeDiagnostic(errorMessage(body))
}

// SanitizeDiagnostic cleans a complete error message before displaying it.
// Pass credentials from the failed request, including any sent in its body.
func SanitizeDiagnostic(message string, credentials ...string) string {
	message = terminaltext.Clean(message)
	if int64(len(message)) > MaxErrorBodyBytes {
		return strings.TrimSpace(ErrorBodyTruncatedMarker)
	}
	for _, secret := range credentials {
		secret = strings.Trim(secret, " \t")
		if secret == "" {
			continue
		}
		message = redactCredential(message, secret)
		if int64(len(message)) > MaxErrorBodyBytes {
			return strings.TrimSpace(ErrorBodyTruncatedMarker)
		}
	}
	return strings.TrimSpace(message)
}

var shortWord = regexp.MustCompile(`^\w{1,3}$`)

func redactCredential(message, secret string) string {
	// Match short placeholder keys as tokens so "t" leaves "not available" intact.
	if shortWord.MatchString(secret) {
		return regexp.MustCompile(`\b`+secret+`\b`).ReplaceAllString(message, "[redacted]")
	}
	// Match reflected URL and JSON spellings without reprocessing replacements.
	quoted, _ := json.Marshal(secret)
	return strings.NewReplacer(
		url.QueryEscape(secret), "[redacted]",
		url.PathEscape(secret), "[redacted]",
		string(quoted[1:len(quoted)-1]), "[redacted]",
		secret, "[redacted]",
	).Replace(message)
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
