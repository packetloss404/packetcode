// Package redact removes known credential values from output, retaining
// the original spelling of unrelated text.
package redact

import (
	"encoding/base64"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

var (
	bearerSecretRE = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`)
	credentialKVRE = regexp.MustCompile(`(?i)\b(api[_-]?key|access[_-]?token|refresh[_-]?token|id[_-]?token|client[_-]?secret|token|secret|password)(["']?\s*[:=]\s*["']?)[^"',&\s}]+`)
	authHeaderRE   = regexp.MustCompile(`(?i)\b(authorization|proxy-authorization|x-api-key)(["']?\s*:\s*["']?)(?:basic\s+|bearer\s+)?[^"',;\s}]+`)
	cookieHeaderRE = regexp.MustCompile(`(?i)\b(set-cookie|cookie)(["']?\s*:\s*["']?)[^\r\n}]+`)
	urlUserInfoRE  = regexp.MustCompile(`(?i)(https?://)[^/@\s]+@`)
	urlQueryKeyRE  = regexp.MustCompile(`(?i)([?&](?:api(?:[_-]|%5f|%2d)?key|access(?:[_-]|%5f|%2d)?token|refresh(?:[_-]|%5f|%2d)?token|id(?:[_-]|%5f|%2d)?token|client(?:[_-]|%5f|%2d)?secret|token|secret|password)=)[^&#\s]+`)
)

// Common masks common credential fields even when their value is unknown.
func Common(text string) string {
	text = bearerSecretRE.ReplaceAllString(text, "Bearer [REDACTED]")
	text = authHeaderRE.ReplaceAllString(text, `${1}${2}[REDACTED]`)
	text = cookieHeaderRE.ReplaceAllString(text, `${1}${2}[REDACTED]`)
	text = urlUserInfoRE.ReplaceAllString(text, `${1}[REDACTED]@`)
	text = urlQueryKeyRE.ReplaceAllString(text, `${1}[REDACTED]`)
	return credentialKVRE.ReplaceAllString(text, `${1}${2}[REDACTED]`)
}

// SensitiveField marks common credential fields even if their values are unknown.
func SensitiveField(name string) bool {
	name = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), "-", "_")
	switch name {
	case "authorization", "proxy_authorization", "cookie", "set_cookie", "apikey", "api_key", "token", "secret", "password":
		return true
	}
	return strings.HasSuffix(name, "_api_key") || strings.HasSuffix(name, "_token") ||
		strings.HasSuffix(name, "_password") || strings.HasSuffix(name, "_secret")
}

// HeaderValue identifies credential-bearing header values without treating
// ordinary headers like the content type or user agent as secrets.
func HeaderValue(name, value string) string {
	name = strings.ToLower(name)
	switch {
	case name == "authorization" || name == "proxy-authorization":
		if _, token, ok := strings.Cut(value, " "); ok {
			return strings.TrimSpace(token)
		}
	case !strings.HasSuffix(name, "-key") && !strings.HasSuffix(name, "-token") && !strings.HasSuffix(name, "-secret"):
		return ""
	}
	return strings.TrimSpace(value)
}

// Filter is safe to share across independent jobs and streams.
type Filter struct {
	short     []*regexp.Regexp
	matchers  []compiledSecretMatcher
	lookahead int
}

// compiledSecretMatcher uses KMP so hostile near-matches stay linear in the
// bounded input plus credential length.
type compiledSecretMatcher struct {
	needle  []byte
	failure []int
}

var shortWord = regexp.MustCompile(`^\w{1,3}$`)

// New precompiles raw and encoded candidates. Short placeholder words
// only match standalone tokens in complete diagnostics.
func New(secretValues ...string) *Filter {
	f := &Filter{}
	candidates := make(map[string]struct{})
	for _, secret := range secretValues {
		if secret == "" {
			continue
		}
		if shortWord.MatchString(secret) {
			f.short = append(f.short, regexp.MustCompile("\\b"+secret+"\\b"))
			continue
		}
		rawCandidates := []string{
			secret,
			url.QueryEscape(secret),
			base64.StdEncoding.EncodeToString([]byte(secret)),
			base64.RawStdEncoding.EncodeToString([]byte(secret)),
			base64.URLEncoding.EncodeToString([]byte(secret)),
			base64.RawURLEncoding.EncodeToString([]byte(secret)),
		}
		for _, candidate := range rawCandidates {
			if candidate != "" {
				candidates[candidate] = struct{}{}
			}
		}
	}
	for candidate := range candidates {
		f.matchers = append(f.matchers, compileSecretMatcher(candidate))
		f.lookahead = max(f.lookahead, len(candidate)*6)
	}
	return f
}

func compileSecretMatcher(secret string) compiledSecretMatcher {
	needle := []byte(secret)
	failure := make([]int, len(needle))
	for i, matched := 1, 0; i < len(needle); i++ {
		for matched > 0 && needle[i] != needle[matched] {
			matched = failure[matched-1]
		}
		if needle[i] == needle[matched] {
			matched++
		}
		failure[i] = matched
	}
	return compiledSecretMatcher{needle: needle, failure: failure}
}

// Lookahead is an upper bound on the size of one escaped match.
func (f *Filter) Lookahead() int {
	if f == nil {
		return 0
	}
	return f.lookahead
}

// Text is for complete user-visible diagnostics, before preview truncation.
func (f *Filter) Text(text string) string {
	return Common(f.Replace(text, "[REDACTED]"))
}

// Replace matches only known values, so ordinary assistant text can discuss
// credential fields without triggering the broader diagnostic patterns.
func (f *Filter) Replace(text, marker string) string {
	out, _, _ := f.process(text, marker, true)
	if f != nil {
		for _, re := range f.short {
			out = re.ReplaceAllLiteralString(out, marker)
		}
	}
	return out
}

// Split emits only the safe prefix. Prepend pending to the next delta on
// this same logical channel. A clean end may flush pending unchanged.
func (f *Filter) Split(text string) (safe, pending string, matched bool) {
	return f.process(text, "[REDACTED]", false)
}

type span struct{ start, end int }

const (
	percent = 1 << iota
	jsonEscape
)

func (f *Filter) process(text, marker string, final bool) (string, string, bool) {
	if f == nil || len(f.matchers) == 0 || text == "" {
		return text, "", false
	}
	var spans []span
	hold := len(text)
	// Inspect the literal form too. A credential may itself contain an
	// escape-looking sequence. Keep percent and JSON decoding independent
	// for the same reason.
	modes := 0
	if strings.Contains(text, "%") {
		modes |= percent
	}
	if strings.Contains(text, "\\") {
		modes |= jsonEscape
	}
	for mode := 0; mode <= modes; mode++ {
		if mode&modes != mode {
			continue
		}
		for _, m := range f.matchers {
			if final && len(text) < len(m.needle) {
				continue
			}
			if mode == 0 && strings.IndexByte(text, m.needle[0]) < 0 {
				continue
			}
			var partial int
			spans, partial = m.scan(text, mode, spans, final)
			hold = min(hold, partial)
		}
	}
	if len(spans) == 0 {
		return text[:hold], text[hold:], false
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	var out strings.Builder
	last := 0
	for _, s := range spans {
		if s.start >= last {
			out.WriteString(text[last:s.start])
			out.WriteString(marker)
		}
		last = max(last, s.end)
	}
	hold = max(hold, last)
	out.WriteString(text[last:hold])
	return out.String(), text[hold:], true
}

// scan tracks the byte offsets of potential matches in the original text.
// This prevents leaking fragments when an escape or key spans SSE frames.
func (m compiledSecretMatcher) scan(text string, mode int, spans []span, final bool) ([]span, int) {
	var local [128]int
	starts := local[:]
	if size := min(len(text), len(m.needle)); size > len(local) {
		starts = make([]int, size)
	}
	count, matched := 0, 0
	i := 0
	for i < len(text) {
		n := 1
		var buf [utf8.UTFMax]byte
		decoded := text[i : i+1]
		if mode&percent != 0 && text[i] == '%' {
			if !final && len(text)-i < 3 {
				break
			}
			if len(text)-i >= 3 {
				hi, ok1 := hexNibble(text[i+1])
				lo, ok2 := hexNibble(text[i+2])
				if ok1 && ok2 {
					buf[0] = hi<<4 | lo
					decoded = string(buf[:1])
					n = 3
				}
			}
		} else if mode&jsonEscape != 0 && text[i] == '\\' {
			if value, consumed, ok := decodeJSONEscape(text[i:]); ok {
				decoded = string(utf8.AppendRune(buf[:0], value))
				n = consumed
			} else if !final && incompleteEscape(text[i:]) {
				break
			}
		}
		for j := 0; j < len(decoded); j++ {
			b := decoded[j]
			starts[count%len(m.needle)] = i
			count++
			for matched > 0 && b != m.needle[matched] {
				matched = m.failure[matched-1]
			}
			if b == m.needle[matched] {
				matched++
			}
			if matched == len(m.needle) {
				spans = append(spans, span{starts[(count-matched)%len(m.needle)], i + n})
				matched = m.failure[matched-1]
			}
		}
		i += n
	}
	if !final && matched > 0 {
		i = starts[(count-matched)%len(m.needle)]
	}
	return spans, i
}

func incompleteEscape(s string) bool {
	if len(s) == 1 {
		return true
	}
	if s[1] != 'u' && s[1] != 'U' {
		return false
	}
	if len(s) < 6 {
		return true
	}
	high, ok := decodeJSONHexRune(s)
	return ok && high >= 0xd800 && high <= 0xdbff && len(s) < 12
}

func decodeJSONEscape(value string) (rune, int, bool) {
	if len(value) < 2 || value[0] != '\\' {
		return 0, 0, false
	}
	switch value[1] {
	case '"', '\\', '/':
		return rune(value[1]), 2, true
	case 'b':
		return '\b', 2, true
	case 'f':
		return '\f', 2, true
	case 'n':
		return '\n', 2, true
	case 'r':
		return '\r', 2, true
	case 't':
		return '\t', 2, true
	case 'u', 'U':
		first, ok := decodeJSONHexRune(value)
		if !ok {
			return 0, 0, false
		}
		if first < 0xD800 || first > 0xDFFF {
			return first, 6, true
		}
		if first > 0xDBFF || len(value) < 12 || value[6] != '\\' || value[7] != 'u' && value[7] != 'U' {
			return 0, 0, false
		}
		second, ok := decodeJSONHexRune(value[6:])
		if !ok || second < 0xDC00 || second > 0xDFFF {
			return 0, 0, false
		}
		return utf16.DecodeRune(first, second), 12, true
	default:
		return 0, 0, false
	}
}

func decodeJSONHexRune(value string) (rune, bool) {
	if len(value) < 6 || value[0] != '\\' || value[1] != 'u' && value[1] != 'U' {
		return 0, false
	}
	var decoded rune
	for i := 2; i < 6; i++ {
		nibble, ok := hexNibble(value[i])
		if !ok {
			return 0, false
		}
		decoded = decoded<<4 | rune(nibble)
	}
	return decoded, true
}

func hexNibble(value byte) (byte, bool) {
	switch {
	case value >= '0' && value <= '9':
		return value - '0', true
	case value >= 'a' && value <= 'f':
		return value - 'a' + 10, true
	case value >= 'A' && value <= 'F':
		return value - 'A' + 10, true
	default:
		return 0, false
	}
}
