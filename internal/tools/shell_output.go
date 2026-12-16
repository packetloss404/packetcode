package tools

import (
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

// SetShellOutputFilter is called before publishing a runtime's registry.
// A job-local command may spill only to that job's read_tool_output store.
func SetShellOutputFilter(reg *Registry, filter *redact.Filter) {
	cmd := shellTool(reg)
	if cmd == nil {
		return
	}
	cmd.filter = filter
	if raw, ok := reg.Get("read_tool_output"); ok {
		if reader, ok := raw.(*ReadToolOutputTool); ok {
			cmd.output = reader.store
		}
	}
}

func shellTool(reg *Registry) *ExecuteCommandTool {
	if reg == nil {
		return nil
	}
	raw, _ := reg.Get("execute_command")
	cmd, _ := raw.(*ExecuteCommandTool)
	return cmd
}

// shellOutput filters before fan-out to live display, transcripts, job
// windows and disk. Split handles configured keys spanning writes. Holding
// incomplete lines also masks conventional credential fields before paging.
type shellOutput struct {
	dst              io.Writer
	filter           *redact.Filter
	pending, partial string
	needsNewline     bool
	suppress         bool
}

// A no-newline producer must not hide an unbounded credential value by
// placing the label at the byte boundary where we flush for memory safety.
// Suppress the rest of such a line. Retain enough overlap to recognize a
// partial field or URL introducer split across flushes.
var longSecretLine = regexp.MustCompile(`(?i)(?:\b(?:api(?:[_-]|%5f|%2d)?key|access(?:[_-]|%5f|%2d)?token|refresh(?:[_-]|%5f|%2d)?token|id(?:[_-]|%5f|%2d)?token|client(?:[_-]|%5f|%2d)?secret|token|secret|password|bearer|authorization|cookie)\b|https?://)`)

func (w *shellOutput) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		k := min(32<<10, len(p))
		safe, partial, _ := w.filter.Split(w.partial + string(p[:k]))
		w.partial = strings.Clone(partial)
		p = p[k:]
		if w.suppress {
			_, rest, newline := strings.Cut(safe, "\n")
			if !newline {
				continue
			}
			w.suppress = false
			safe = "\n" + rest
		}
		w.pending += safe
		if line := strings.LastIndexByte(w.pending, '\n'); line >= 0 {
			w.flush(line + 1)
		}
		if len(w.pending) >= 32<<10 {
			if match := longSecretLine.FindStringIndex(w.pending); match != nil {
				w.pending = w.pending[:match[0]] + "[REDACTED remainder of long line]"
				w.flush(len(w.pending))
				w.suppress = true
				continue
			}
			end := len(w.pending) - 64
			for end > 0 && !utf8.RuneStart(w.pending[end]) {
				end--
			}
			if end == 0 {
				end = len(w.pending) - 64
			}
			w.flush(end)
		}
	}
	return n, nil
}

func (w *shellOutput) finish() {
	if w.suppress {
		return
	}
	w.pending += w.partial
	w.partial = ""
	w.flush(len(w.pending))
}

func (w *shellOutput) flush(n int) {
	if n == 0 {
		return
	}
	text := w.filter.Text(terminaltext.Clean(w.pending[:n]))
	w.pending = w.pending[n:]
	if text != "" {
		_, _ = io.WriteString(w.dst, text)
		w.needsNewline = !strings.HasSuffix(text, "\n")
	}
}
