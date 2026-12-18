package app

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
)

func (a *App) handleQueueCommand(args []string, original ...string) (tea.Model, tea.Cmd) {
	sub, index, err := parseQueueArgs(args)
	if err != nil {
		a.conversation.AppendSystem("queue: " + err.Error())
		return a, nil
	}
	if index > len(a.queuedInputs) && sub != "list" {
		a.conversation.AppendSystem(fmt.Sprintf("queue: index %d out of range", index))
		return a, nil
	}
	switch sub {
	case "":
		a.conversation.AppendSystem(a.renderQueue())
	case "list":
		a.conversation.AppendSystem(a.renderQueuePage(index))
	case "pause":
		if len(a.queuedInputs) == 0 {
			a.conversation.AppendSystem("queue: no queued prompts")
		} else if a.queuePaused {
			a.conversation.AppendSystem("queue already paused · /queue resume to continue")
		} else {
			a.pauseQueuedInputs()
		}
	case "resume":
		if len(a.queuedInputs) == 0 {
			a.queuePaused = false
			a.conversation.AppendSystem("queue: no queued prompts")
			return a, nil
		}
		if a.streaming {
			a.conversation.AppendSystem("queue: wait for the current turn to finish, then use /queue resume")
			return a, nil
		}
		a.queuePaused = false
		a.conversation.AppendSystem("resuming queued prompts from the next unsent draft")
		return a.startNextQueuedInput()
	case "clear":
		if a.clearQueuedInputs() == 0 {
			a.conversation.AppendSystem("queue: no queued prompts")
		}
	case "drop":
		dropped := a.removeQueuedInput(index)
		a.stopQueuedProducers([]queuedInput{dropped})
		a.conversation.AppendSystem(fmt.Sprintf("dropped queued prompt %d: %s", index, truncOneLine(dropped.queueLabel(), 80)))
	case "move":
		to, err := strconv.Atoi(args[2])
		if err != nil || to < 1 || to > len(a.queuedInputs) {
			a.conversation.AppendSystem("queue: choose a valid destination index from /queue")
			return a, nil
		}
		if slices.ContainsFunc(a.queuedInputs[min(index, to)-1:max(index, to)], queuedInput.generated) {
			a.conversation.AppendSystem("queue: cannot move a prompt across an automatic or image entry")
			return a, nil
		}
		q := a.queuedInputs[index-1]
		other := slices.Delete(a.queuedInputs, index-1, index)
		a.queuedInputs = slices.Insert(other, to-1, q)
		a.conversation.AppendSystem(fmt.Sprintf("moved queued prompt %d to %d", index, to))
	case "edit", "take":
		q := a.queuedInputs[index-1]
		if q.generated() {
			a.conversation.AppendSystem("queue: cannot edit or take an automatic or image entry. Use /queue drop to discard it.")
			return a, nil
		}
		if sub == "take" || len(args) == 2 {
			a.reclaimQueuedInput(index, q, sub == "edit")
			return a, nil
		}
		a.editQueuedInput(index, q, queueEditText(args, original))
	}
	return a, nil
}

func (q queuedInput) generated() bool {
	return q.images != nil || q.goal != nil || q.plan != nil || q.LoopID != "" || q.SourceLoopID != ""
}

func (q queuedInput) queueLabel() string {
	if q.Invocation != "" {
		return q.Invocation
	}
	if q.Display == "" && (q.generated() || q.Authored || q.SkillGrant != nil) {
		return "(generated prompt)"
	}
	return q.Label()
}

func (a *App) removeQueuedInput(index int) queuedInput {
	q := a.queuedInputs[index-1]
	a.queuedInputs = slices.Delete(a.queuedInputs, index-1, index)
	if len(a.queuedInputs) == 0 {
		a.queuePaused = false
	}
	a.refreshTopBar()
	return q
}

// A cancelled generation may already have invoked tools. Only recover
// unsent human drafts. A token count is still before generation, so
// retain its original invocation ahead of anything typed during the count.
func (a *App) parkCancelledQueue() {
	if turn := a.preflight; turn != nil && !turn.parked {
		turn.parked = true
		q := turn.opt.queued()
		cur := a.deps.Sessions.Current()
		if !q.generated() && cur != nil && cur.ID == turn.sessionID {
			a.queuedInputs = slices.Insert(a.queuedInputs, 0, q)
			if turn.opt.emitUser {
				a.conversation.AppendQueuedUser(q.queueLabel())
			}
		}
	}
	var automatic []queuedInput
	a.queuedInputs = slices.DeleteFunc(a.queuedInputs, func(q queuedInput) bool {
		if !q.generated() {
			return false
		}
		automatic = append(automatic, q)
		return true
	})
	a.stopQueuedProducers(automatic)
	if len(a.queuedInputs) == 0 {
		a.queuePaused = false
	}
	a.pauseQueuedInputs()
	a.refreshTopBar()
}

// Dropping a scheduled iteration must also retire its producer. Otherwise
// /loop list would keep a stalled loop or enqueue the same command again.
func (a *App) stopQueuedProducers(removed []queuedInput) {
	for _, q := range removed {
		if q.goal != nil && q.goal == a.goal {
			a.finishGoal("queued goal discarded")
		}
		id := q.SourceLoopID
		if id == "" {
			id = q.LoopID
		}
		if id != "" && a.loops[id] != nil {
			a.stopLoop([]string{id})
		}
	}
}

// Skip the three command tokens and exactly one delimiter. strings.Fields
// cannot preserve indentation, paragraphs or trailing whitespace.
func queueEditText(args, original []string) string {
	if len(original) == 0 {
		return strings.Join(args[2:], " ")
	}
	s := original[0]
	for range 3 {
		s = strings.TrimLeftFunc(s, unicode.IsSpace)
		i := strings.IndexFunc(s, unicode.IsSpace)
		if i < 0 {
			return ""
		}
		_, width := utf8.DecodeRuneInString(s[i:])
		s = s[i+width:]
	}
	return s
}

func (a *App) reclaimQueuedInput(index int, q queuedInput, edit bool) {
	if q.Invocation == "" && (q.Authored || q.SkillGrant != nil || len(q.Attached) > 0) {
		a.conversation.AppendSystem("queue: the original command is unavailable. Drop it and submit a new command.")
		return
	}
	draft := q.queueLabel()
	if edit {
		// Counting can still prepend a deferred prompt and shift this
		// index while the user is composing the replacement.
		if a.preflight != nil || slices.ContainsFunc(a.queuedInputs[:index-1], queuedInput.generated) {
			a.conversation.AppendSystem("queue: position may change. Use /queue edit <n> <text> to replace it directly.")
			return
		}
		draft = fmt.Sprintf("/queue edit %d %s", index, draft)
	} else if q.Invocation == "" {
		// A literal slash (including //) must stay literal on resubmission.
		trimmed := strings.TrimLeftFunc(draft, unicode.IsSpace)
		if strings.HasPrefix(trimmed, "/") {
			draft = draft[:len(draft)-len(trimmed)] + "/" + trimmed
		}
	}
	a.input.SetValue(draft)
	if a.input.Value() != draft {
		a.input.Reset()
		a.conversation.AppendSystem("queue: the editor cannot preserve this text. The prompt is still queued.")
		return
	}
	if edit {
		a.conversation.AppendSystem("Edit the text after the index and press Enter to save. The original stays queued until then.")
	} else {
		a.removeQueuedInput(index)
		a.conversation.AppendSystem(fmt.Sprintf("moved queued prompt %d back to the input", index))
	}
	a.pauseQueuedInputs()
}

func (a *App) editQueuedInput(index int, q queuedInput, text string) {
	opt := turnOptions{display: text, text: text}
	if q.Invocation != "" {
		name, _, ok := parseSlashCommandFields(q.Invocation)
		newName, _, valid := parseSlashCommandFields(text)
		cmd, found := a.slashRegistry().Lookup(name)
		if !ok || !valid || name != newName || !found || cmd.Builtin || cmd.Skill != q.Authored {
			a.conversation.AppendSystem("queue: keep the original command name or use /queue take to start a different prompt")
			return
		}
		// Re-expand only user-supplied arguments and derive grants afresh.
		opt = a.prepareCustomCommand(cmd, text, name)
	} else if q.Authored || q.SkillGrant != nil || len(q.Attached) > 0 {
		a.conversation.AppendSystem("queue: the original command is unavailable. Drop it and submit a new command.")
		return
	}
	if strings.TrimSpace(opt.text) == "" {
		a.conversation.AppendSystem("queue: empty edits are ignored. Use /queue drop to discard a prompt.")
		return
	}
	// An edit changes what the provider sees, so run normal preflight and
	// compaction checks again even if the previous draft had done them.
	updated := opt.queued()
	updated.At = q.At
	a.queuedInputs[index-1] = updated
	a.conversation.AppendSystem(fmt.Sprintf("edited queued prompt %d: %s", index, truncOneLine(updated.queueLabel(), 100)))
}

const queuePageSize = 20

func (a *App) renderQueue() string {
	return a.renderQueuePage(1)
}

func (a *App) renderQueuePage(page int) string {
	if len(a.queuedInputs) == 0 {
		return "queue: no queued prompts"
	}
	pages := 1 + (len(a.queuedInputs)-1)/queuePageSize
	if page < 1 || page > pages {
		return fmt.Sprintf("queue: choose a page from 1 to %d", pages)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "queued prompts (%d)\n", len(a.queuedInputs))
	if a.queuePaused {
		b.WriteString("paused · /queue resume starts with the next unsent draft · /queue clear to discard\n")
	}
	now := time.Now()
	start := (page - 1) * queuePageSize
	limit := min(len(a.queuedInputs), start+queuePageSize)
	for i := start; i < limit; i++ {
		q := a.queuedInputs[i]
		label := truncOneLine(q.queueLabel(), 100)
		if q.images != nil {
			label = fmt.Sprintf("[%d images for %s/%s] %s", len(q.images.Images), q.images.Provider.Slug(), q.images.Model, label)
		} else if q.generated() {
			label = "[automatic] " + label
		}
		fmt.Fprintf(&b, "%2d  %s  %s\n", i+1, padRight(roundedAge(q.At, now), 6), label)
	}
	if pages > 1 {
		fmt.Fprintf(&b, "page %d of %d · /queue list <page>\n", page, pages)
	}
	b.WriteString("/queue edit <n> · move <from> <to> · take <n> · drop <n>")
	return strings.TrimRight(b.String(), "\n")
}

func (a *App) pauseQueuedInputs() {
	if len(a.queuedInputs) == 0 || a.queuePaused {
		return
	}
	a.queuePaused = true
	a.conversation.AppendSystem(fmt.Sprintf("paused %d queued %s · /queue to review, /queue resume to continue, /queue clear to discard", len(a.queuedInputs), plural(len(a.queuedInputs), "prompt", "prompts")))
	a.refreshTopBar()
}

// truncOneLine collapses s to a single space-separated line and clips it to
// n runes, spending the last three on an ellipsis when there is room for one.
// Rune-based throughout: byte slicing would split a multi-byte character and
// emit a replacement glyph into a table cell, and the padRight helpers that
// align those cells count runes too.
func truncOneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) <= n {
		return s
	}
	if n <= 3 {
		return trunc(s, n)
	}
	return trunc(s, n-3) + "..."
}
