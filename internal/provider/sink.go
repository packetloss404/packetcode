package provider

import (
	"context"
	"errors"
	"strings"

	"github.com/packetcode/packetcode/internal/redact"
)

// StreamSink is the send side of a provider's event channel, bound to the
// turn's context.
//
// Every provider parses its own wire format and then pushes StreamEvents down
// an 8-buffered channel. Those sends used to be bare — `ch <- ev` with no
// select on ctx.Done() — in five parsers, sixty-nine places. Nothing has
// deadlocked, because the consumer in internal/agent drains until the channel
// closes; but that made "the consumer always drains" a contract held by
// convention across five files rather than by construction. A consumer that
// returns early, in any future refactor, strands the parser goroutine on a
// full buffer forever, holding the response body and the stall guard with it.
//
// The sink exists so the guarantee is structural. A parser cannot send without
// going through it, and the sink cannot send without observing cancellation.
//
// Not safe for concurrent use: each parser owns one and runs in one goroutine,
// which is what lets Send stay this small.
type StreamSink struct {
	ctx              context.Context
	ch               chan<- StreamEvent
	credentials      []string
	filter           *redact.Filter
	text, reasoning  string
	reasoningSummary bool
	args             map[int]string
}

// NewStreamSink binds a channel to a context for the life of one stream.
func NewStreamSink(ctx context.Context, ch chan<- StreamEvent, credentials ...string) *StreamSink {
	// Tiny placeholder keys are common on local servers. Only match these
	// in diagnostics, where SanitizeDiagnostic enforces word boundaries.
	var values []string
	for _, key := range credentials {
		if len(key) > 3 {
			values = append(values, key)
		}
	}
	return &StreamSink{ctx: ctx, ch: ch, credentials: credentials, filter: redact.New(values...)}
}

// Send delivers one event. A false result stops parsing on cancellation
// or after reporting a tool call containing a credential.
func (s *StreamSink) Send(ev StreamEvent) bool {
	if s == nil {
		return false
	}
	if ev.Error != nil && s.ctx.Value(imageRequestKey{}) == true {
		// Keep cancellation, stall and refusal identities for error handling.
		ev.Error = streamError{"image request interrupted (provider details withheld)", ev.Error}
	} else if ev.Error != nil {
		raw := ev.Error.Error()
		clean := redact.Common(SanitizeDiagnostic(raw, s.credentials...))
		if clean != raw {
			ev.Error = streamError{clean, ev.Error}
		}
	}
	if s.filter.Lookahead() == 0 {
		return s.send(ev)
	}
	switch ev.Type {
	case EventTextDelta, EventReasoningDelta:
		pending := &s.text
		if ev.Type == EventReasoningDelta {
			pending = &s.reasoning
			// A retained credential prefix can span event kinds. Never
			// promote a mixed chunk to a provider summary.
			s.reasoningSummary = ev.Summary && (*pending == "" || s.reasoningSummary)
			ev.Summary = s.reasoningSummary
		}
		safe, tail, _ := s.filter.Split(*pending + ev.TextDelta)
		*pending = strings.Clone(tail)
		if safe == "" {
			return true
		}
		ev.TextDelta = safe
	case EventToolCallStart, EventToolCallDelta, EventToolCallEnd:
		if ev.ToolCall != nil {
			delta := *ev.ToolCall
			if !s.filterCall(&delta, ev.Type) {
				return false
			}
			ev.ToolCall = &delta
		}
	case EventDone:
		// Failure and cancellation deliberately discard possible prefixes.
		if len(s.args) > 0 {
			return s.refuseCall()
		}
		for _, delta := range []StreamEvent{{Type: EventReasoningDelta, Summary: s.reasoningSummary, TextDelta: s.reasoning}, {Type: EventTextDelta, TextDelta: s.text}} {
			if delta.TextDelta != "" && !s.send(delta) {
				return false
			}
		}
		s.text, s.reasoning = "", ""
	}
	return s.send(ev)
}

type streamError struct {
	message string
	cause   error
}

func (e streamError) Error() string { return e.message }
func (e streamError) Unwrap() error { return e.cause }

// A redacted tool argument could run a different command. Reject the turn
// instead, and keep argument prefixes isolated for parallel tool calls.
func (s *StreamSink) filterCall(tc *ToolCallDelta, kind EventType) bool {
	for _, v := range []string{tc.ID, tc.Name} {
		if s.filter.Replace(v, "") != v {
			return s.refuseCall()
		}
	}
	if kind == EventToolCallEnd {
		if tail := s.args[tc.Index]; tail != "" {
			delete(s.args, tc.Index)
			return s.send(StreamEvent{Type: EventToolCallDelta, ToolCall: &ToolCallDelta{Index: tc.Index, ArgumentsDelta: tail}})
		}
		return true
	}
	if tc.ArgumentsDelta != "" {
		safe, tail, match := s.filter.Split(s.args[tc.Index] + tc.ArgumentsDelta)
		if match {
			return s.refuseCall()
		}
		if tail != "" {
			if s.args == nil {
				s.args = make(map[int]string)
			}
			s.args[tc.Index] = strings.Clone(tail)
		} else {
			delete(s.args, tc.Index)
		}
		tc.ArgumentsDelta = safe
	}
	return true
}

// SafeToolCall checks the assembled values before a strict provider releases
// any member of a batch. Never rewrite executable arguments to hide a key.
func (s *StreamSink) SafeToolCall(call ToolCall) bool {
	for _, v := range []string{call.ID, call.Name, call.Arguments} {
		if s.filter.Replace(v, "") != v {
			return false
		}
	}
	return true
}

func (s *StreamSink) refuseCall() bool {
	s.send(StreamEvent{Type: EventError, Error: errors.New("refused unsafe or incomplete provider tool call")})
	return false
}

func (s *StreamSink) send(ev StreamEvent) bool {
	// The non-blocking attempt first. The buffer is almost always free, and
	// this keeps the common path off the select's context read.
	select {
	case s.ch <- ev:
		return true
	default:
	}
	select {
	case s.ch <- ev:
		return true
	case <-s.ctx.Done():
		return false
	}
}

// Text sends a text delta. Empty deltas are dropped rather than sent: a
// provider that emits them would otherwise wake the UI for nothing.
func (s *StreamSink) Text(delta string) bool {
	if delta == "" {
		return true
	}
	return s.Send(StreamEvent{Type: EventTextDelta, TextDelta: delta})
}

// Reasoning sends a reasoning delta, with the same empty-delta rule as Text.
func (s *StreamSink) Reasoning(delta string) bool {
	if delta == "" {
		return true
	}
	return s.Send(StreamEvent{Type: EventReasoningDelta, TextDelta: delta})
}

// Fail sends an error event. A nil error is not an error and is dropped, so a
// caller can forward a maybe-error without guarding every site.
func (s *StreamSink) Fail(err error) bool {
	if err == nil {
		return true
	}
	return s.Send(StreamEvent{Type: EventError, Error: err})
}

// Done sends the terminal event.
func (s *StreamSink) Done() bool {
	return s.Send(StreamEvent{Type: EventDone})
}
