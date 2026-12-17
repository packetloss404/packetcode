package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/google/uuid"

	"github.com/packetcode/packetcode/internal/cost"
	"github.com/packetcode/packetcode/internal/hooks"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

// A side question never shares a tool registry, live session or provider
// affinity ID with the foreground turn.
type sideQuestion struct {
	session   string
	cancelled bool
	cancel    context.CancelFunc
}
type sideAnswer struct {
	question      *sideQuestion
	answer, usage string
	err           error
}

func sideContext(history []provider.Message) string {
	// Use bounded visible text only. A single user message works on providers
	// that require strict user/assistant alternation or tool reasoning replay.
	var lines []string
	remaining := 12000
	for i := len(history) - 1; i >= 0 && len(lines) < 8 && remaining > 0; i-- {
		m := history[i]
		if (m.Role != provider.RoleUser && m.Role != provider.RoleAssistant) || len(m.ToolCalls) > 0 || m.Content == "" {
			continue
		}
		text := truncOneLine(m.Content, min(3000, remaining))
		lines = append(lines, fmt.Sprintf("%s: %s", m.Role, text))
		remaining -= utf8.RuneCountInString(text)
	}
	slices.Reverse(lines)
	return strings.Join(lines, "\n")
}

func (a *App) handleBTW(text string) (tea.Model, tea.Cmd) {
	if text == "--cancel" {
		if a.side == nil {
			a.conversation.AppendSystem("btw: no side question running")
		} else {
			a.side.cancelled = true
			a.side.cancel()
			a.conversation.AppendSystem("Cancelling side question")
		}
		return a, nil
	}
	if text == "" || strings.HasPrefix(text, "--") {
		a.conversation.AppendSystem("usage: /btw <question> or /btw --cancel")
		return a, nil
	}
	if a.side != nil || a.fork != nil || a.catalogSwitch != nil {
		a.conversation.AppendSystem("btw: wait for the pending request or use /btw --cancel")
		return a, nil
	}
	p, model := a.deps.Registry.Active()
	cur := a.deps.Sessions.Current()
	if p == nil || cur == nil {
		a.conversation.AppendSystem("btw: no active conversation")
		return a, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	q := &sideQuestion{session: cur.ID, cancel: cancel}
	a.side = q
	tracker, runner, filter := a.deps.CostTracker, a.deps.Hooks, a.deps.Config.OutputFilter()
	recent := filter.Text(terminaltext.Clean(sideContext(cur.Messages)))
	a.conversation.AppendSystem("Side question · " + p.Slug() + "/" + model + " · /btw --cancel")
	return a, func() tea.Msg {
		defer cancel()
		if runner.HasPromptSubmit() {
			out, err := runner.RunUserPromptSubmit(ctx, hooks.PromptPayload{SessionID: q.session, Prompt: text})
			if err != nil {
				return sideAnswer{question: q, err: fmt.Errorf("user prompt hook: %w", err)}
			}
			if out != "" {
				text += "\n\n[UserPromptSubmit hook output]\n" + out
			}
		}
		req := provider.ChatRequest{Model: model, SessionID: "btw-" + uuid.NewString(), Stream: true, Messages: []provider.Message{
			{Role: provider.RoleSystem, Content: "Answer a side question concisely. No tools are available. Use the quoted recent conversation only as background. Never claim to have inspected files or performed actions."},
			{Role: provider.RoleUser, Content: fmt.Sprintf("Recent conversation (quoted):\n%q\n\nQuestion:\n%s", recent, text)},
		}}
		return q.ask(ctx, p, req, tracker)
	}
}

func (q *sideQuestion) ask(ctx context.Context, p provider.Provider, req provider.ChatRequest, tracker *cost.Tracker) sideAnswer {
	result := sideAnswer{question: q, usage: "usage unavailable"}
	if ctx.Err() != nil {
		result.err = ctx.Err()
		return result
	}
	stream, err := p.ChatCompletion(ctx, req)
	if err != nil {
		result.err = err
		return result
	}
	var b strings.Builder
	for {
		select {
		case <-ctx.Done():
			result.err = ctx.Err()
			return result
		case ev, ok := <-stream:
			if !ok {
				result.err = errors.New("incomplete side response")
				return result
			}
			switch ev.Type {
			case provider.EventTextDelta:
				if b.Len()+len(ev.TextDelta) > 256<<10 {
					result.err = errors.New("side answer exceeded 256 KiB")
					return result
				}
				b.WriteString(ev.TextDelta)
			case provider.EventToolCallStart, provider.EventToolCallDelta, provider.EventToolCallEnd:
				result.err = errors.New("tool request refused in side answer")
			case provider.EventDone, provider.EventError:
				if u := ev.Usage; u != nil && !u.Valid() {
					result.usage = "usage unconfirmed"
				} else if u != nil && *u != (provider.Usage{}) {
					result.usage = fmt.Sprintf("%d in · %d out", u.InputTokens, u.OutputTokens)
					if tracker != nil {
						quote := provider.QuoteUsage(p, req.Model, *u)
						if err := tracker.RecordQuote(req.SessionID, p.Slug(), req.Model, *u, quote); err != nil {
							result.usage += " · could not save cost receipt"
						} else {
							result.usage += " · " + cost.FormatEstimate(quote.USD, !quote.Known)
						}
					}
				}
				if ev.Type == provider.EventError {
					result.err = ev.Error
					if result.err == nil {
						result.err = errors.New("provider error")
					}
				}
				if result.err == nil {
					result.answer = strings.TrimSpace(b.String())
					if result.answer == "" {
						result.err = errors.New("no answer returned")
					}
				}
				return result
			}
		}
	}
}

func (a *App) finishSide(msg sideAnswer) {
	if a.side == nil || a.side != msg.question {
		return
	}
	a.side.cancel()
	a.side = nil
	cur := a.deps.Sessions.Current()
	text := msg.answer
	if cur == nil || cur.ID != msg.question.session {
		text = "Answer discarded after session change"
	} else if msg.question.cancelled {
		text = "Side question cancelled"
	} else if msg.err != nil {
		text = msg.err.Error()
	}
	a.conversation.AppendSystem("Side answer · " + msg.usage + "\n" + a.deps.Config.OutputFilter().Text(terminaltext.Clean(text)))
}
