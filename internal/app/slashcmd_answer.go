package app

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/tools"
)

// Questions never own the approval modal, inherit a trust decision, or
// consume ordinary input. Only an explicit answer to a live ID releases it.
type questionInbox struct {
	mu      sync.Mutex
	next    uint64
	closed  bool
	pending []*userQuestion
}

type userQuestion struct {
	id, jobID string
	ctx       context.Context
	q         tools.Question
	reply     chan questionReply
	announced bool
}

type questionReply struct {
	answer tools.Answer
	err    error
}

func (u *uiApprover) AskUser(ctx context.Context, jobID string, q tools.Question) (tools.Answer, error) {
	box := &u.questions
	box.mu.Lock()
	if box.closed || ctx.Err() != nil {
		box.mu.Unlock()
		return tools.Answer{}, tools.ErrQuestionUnavailable
	}
	box.next++
	item := &userQuestion{id: fmt.Sprintf("q%d", box.next), jobID: jobID, ctx: ctx, q: q, reply: make(chan questionReply, 1)}
	box.pending = append(box.pending, item)
	box.mu.Unlock()
	u.notifyPending()
	select {
	case reply := <-item.reply:
		return reply.answer, reply.err
	case <-ctx.Done():
		box.mu.Lock()
		box.pending = slices.DeleteFunc(box.pending, func(p *userQuestion) bool { return p == item })
		box.mu.Unlock()
		return tools.Answer{}, ctx.Err()
	}
}

func (u *uiApprover) closeQuestions() {
	box := &u.questions
	box.mu.Lock()
	defer box.mu.Unlock()
	box.closed = true
	for _, item := range box.pending {
		item.reply <- questionReply{err: tools.ErrQuestionUnavailable}
	}
	box.pending = nil
}

func (box *questionInbox) list(unseenOnly bool, jobID string) []*userQuestion {
	box.mu.Lock()
	defer box.mu.Unlock()
	var out []*userQuestion
	for _, item := range box.pending {
		if item.ctx.Err() == nil && (jobID == "" || item.jobID == jobID) && (!unseenOnly || !item.announced) {
			item.announced = true
			out = append(out, item)
		}
	}
	return out
}

func (box *questionInbox) answer(id string, reply questionReply) error {
	box.mu.Lock()
	defer box.mu.Unlock()
	for i, item := range box.pending {
		if item.id != id || item.ctx.Err() != nil {
			continue
		}
		if reply.answer.Choice > len(item.q.Choices) {
			return fmt.Errorf("choice unavailable, use /answer to review the choices")
		}
		box.pending = slices.Delete(box.pending, i, i+1)
		item.reply <- reply
		return nil
	}
	return fmt.Errorf("question unavailable or expired, use /answer for pending questions")
}

func (a *App) announceQuestions() {
	if a.approver != nil {
		for _, item := range a.approver.questions.list(true, "") {
			a.showQuestion(item)
		}
	}
}

func (a *App) showQuestion(item *userQuestion) {
	source := "foreground"
	if item.jobID != "" {
		source = "job " + item.jobID
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Question %s · %s · 5 min limit\n%q", item.id, source, item.q.Text)
	for i, choice := range item.q.Choices {
		fmt.Fprintf(&b, "\n  %d. %q", i+1, choice)
	}
	fmt.Fprintf(&b, "\n/answer %s <text>", item.id)
	if len(item.q.Choices) > 0 {
		fmt.Fprintf(&b, " · /answer %s --choice N", item.id)
	}
	fmt.Fprintf(&b, " · /answer %s --skip\nReplies are saved and sent to the provider. Never include secrets.", item.id)
	a.conversation.AppendSystem(b.String())
}

// Agent View pre-fills the exact ID. Even if this job asks a second question
// before Enter, the draft can only answer the one displayed.
func (a *App) handleAgentAnswer(jobID string) (tea.Model, tea.Cmd) {
	if jobID == "" || !a.agentView.Visible() || a.agentDispatchFocused || a.agentView.SelectedID() != jobID {
		return a, nil
	}
	a.agentView.Hide()
	a.input.Focus()
	items := a.approver.questions.list(false, jobID)
	if len(items) == 0 {
		a.conversation.AppendSystem("That job has no pending question. Use /answer to list questions.")
		return a, nil
	}
	for _, item := range items {
		a.showQuestion(item)
	}
	if len(items) == 1 && a.input.Value() == "" {
		a.input.SetValue("/answer " + items[0].id + " ")
	}
	return a, nil
}

const answerUsage = "usage: /answer [id <text> | id --choice N | id --skip]"

func (a *App) handleAnswerCommand(raw string) (tea.Model, tea.Cmd) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		items := a.approver.questions.list(false, "")
		if len(items) == 0 {
			a.conversation.AppendSystem("No pending questions.")
		}
		for _, item := range items {
			a.showQuestion(item)
		}
		return a, nil
	}
	split := strings.IndexFunc(raw, unicode.IsSpace)
	if split < 1 {
		a.conversation.AppendSystem(answerUsage)
		return a, nil
	}
	id, text := raw[:split], strings.TrimSpace(raw[split:])
	var reply questionReply
	switch {
	case text == "--skip":
		reply.err = tools.ErrQuestionSkipped
	case strings.HasPrefix(text, "--choice "):
		n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(text, "--choice ")))
		if err != nil || n <= 0 {
			a.conversation.AppendSystem(answerUsage)
			return a, nil
		}
		reply.answer.Choice = n
	case strings.HasPrefix(text, "--") && !strings.HasPrefix(text, "-- "):
		a.conversation.AppendSystem(answerUsage)
		return a, nil
	default:
		text = strings.TrimPrefix(text, "-- ")
		if !tools.ValidAnswer(text, a.deps.Config.OutputFilter()) {
			a.conversation.AppendSystem("Answer refused. Send up to 4096 bytes of text without secrets or control characters.")
			return a, nil
		}
		reply.answer.Text = text
	}
	if err := a.approver.questions.answer(id, reply); err != nil {
		a.conversation.AppendSystem("answer: " + err.Error())
	} else if reply.err != nil {
		a.conversation.AppendSystem("Skipped question " + id)
	} else {
		a.conversation.AppendSystem("Answered question " + id)
	}
	return a, nil
}
