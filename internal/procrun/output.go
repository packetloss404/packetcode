package procrun

import (
	"unicode/utf8"

	"github.com/packetcode/packetcode/internal/redact"
)

// Redacted masks a finished command's output. Discard any possible key
// prefix at a truncated boundary and reapply the cap after replacement.
func (b *BoundedBuffer) Redacted(filter *redact.Filter) (string, bool) {
	text := b.String()
	if b.Truncated() {
		text, _, _ = filter.Split(text)
	}
	text = filter.Text(text)
	if len(text) <= b.limit {
		return text, b.Truncated()
	}
	end := max(0, b.limit)
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end], true
}
