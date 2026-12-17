package jobs

import (
	"regexp"
	"strings"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

const (
	activityResponding = "responding"
	maxLiveMessages    = 24
	maxLiveBytes       = 16 << 10
)

// The worker owns the in-flight provider text. Only a bounded prefix of
// the current reply is needed for display. It is cleared at every turn
// boundary, leaving only filtered messages, even if the stream failed.
type liveTranscript struct {
	messages []provider.Message
	bytes    int
	clipped  bool
	current  string
}

// Until the host ends, the apparent hostname might be URL credentials.
var unfinishedAuthority = regexp.MustCompile(`(?i)https?://[^/@\s]*$`)

func liveText(filter *redact.Filter, text string, complete bool) string {
	// A clipped reply, like an interrupted one, must never flush a possible
	// credential prefix. Never start filtering halfway through a secret.
	clipped := len(text) > maxLiveBytes
	text = terminaltext.Clean(text[:min(len(text), maxLiveBytes)])
	if !complete || clipped {
		text, _, _ = filter.Split(text)
		if loc := unfinishedAuthority.FindStringIndex(text); loc != nil {
			text = text[:loc[0]]
		}
	}
	text = filter.Text(text)
	if clipped || len(text) > maxLiveBytes {
		const suffix = "\n[reply clipped]"
		text = strings.ToValidUTF8(text[:min(len(text), maxLiveBytes-len(suffix))], "") + suffix
	}
	return text
}

func (t *liveTranscript) add(msg provider.Message) {
	if msg.Content == "" && msg.Name == "" {
		return
	}
	t.bytes += len(msg.Content) + len(msg.Name)
	for len(t.messages) > 0 && (len(t.messages) >= maxLiveMessages || t.bytes > maxLiveBytes) {
		t.bytes -= len(t.messages[0].Content) + len(t.messages[0].Name)
		t.messages[0] = provider.Message{}
		t.messages = t.messages[1:]
		t.clipped = true
	}
	t.messages = append(t.messages, msg)
}

func (t *liveTranscript) setReply(reply string) {
	// strings.Builder never rewrites an already returned prefix. Do not
	// retain the backing array of a growing reply after crossing the cap.
	if len(reply) > maxLiveBytes {
		reply = strings.Clone(reply[:maxLiveBytes+1])
	}
	t.current = reply
}

func (m *Manager) finishLiveReply(j *Job, complete bool) {
	m.mu.RLock()
	text := j.live.current
	m.mu.RUnlock()
	if text == "" {
		return
	}
	safe := liveText(m.cfg.OutputFilter, text, complete)
	m.mu.Lock()
	j.live.current = ""
	j.live.add(provider.Message{Role: provider.RoleAssistant, Content: safe})
	m.mu.Unlock()
}

func (m *Manager) liveTool(j *Job, name string) {
	// Tool payloads can contain command input, file contents or a user's
	// private reply. Include only the filtered tool name.
	if len(name) > 128 {
		name = "tool"
	}
	name = m.cfg.OutputFilter.Text(terminaltext.Clean(name))
	m.mu.Lock()
	j.live.add(provider.Message{Role: provider.RoleTool, Name: name})
	m.mu.Unlock()
}

// LiveTranscript returns only the header and bounded display messages for
// Agent View. In particular it never loads the sub-session on completion.
func (m *Manager) LiveTranscript(id string) (Snapshot, []provider.Message, bool) {
	m.mu.RLock()
	j := m.jobs[id]
	if j == nil {
		m.mu.RUnlock()
		return Snapshot{}, nil, false
	}
	snap := Snapshot{
		ID: j.ID, State: j.State, Seq: j.Seq, LastActivity: j.LastActivity,
		Provider: j.Provider, Model: j.Model, CreatedAt: j.CreatedAt,
		FinishedAt: j.FinishedAt, CostUSD: j.CostUSD, CostUnpriced: j.CostUnpriced,
	}
	view := j.live
	view.messages = append([]provider.Message(nil), view.messages...)
	m.mu.RUnlock()
	snap.Provider = m.cfg.OutputFilter.Text(snap.Provider)
	snap.Model = m.cfg.OutputFilter.Text(snap.Model)

	// Partial replies are filtered on demand. The normal job update path
	// never transports or persists the live stream.
	if view.current != "" {
		view.add(provider.Message{Role: provider.RoleAssistant, Content: liveText(m.cfg.OutputFilter, view.current, false)})
	}
	msgs := view.messages
	if view.clipped {
		msgs = append([]provider.Message{{Role: provider.RoleSystem, Content: "(earlier output omitted)"}}, msgs...)
	}
	return snap, msgs, true
}
