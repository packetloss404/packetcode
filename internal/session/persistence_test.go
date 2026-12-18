package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/handoff"
	"github.com/packetcode/packetcode/internal/provider"
)

// New and Load used to hand out the manager's own *Session, so a caller could
// mutate state the manager guards with a mutex, from outside it — and Save
// writes whatever m.current points at, so the mutation would silently persist.
// Current was already careful; these two were the doors left open.
func TestManager_NewReturnsACopyNotTheLiveSession(t *testing.T) {
	m := NewManager(t.TempDir())
	s, err := m.New("openai", "gpt-4.1")
	require.NoError(t, err)

	s.Name = "mutated behind the manager's back"
	s.Messages = append(s.Messages, provider.Message{Role: provider.RoleUser, Content: "injected"})

	cur := m.Current()
	require.NotNil(t, cur)
	assert.NotEqual(t, "mutated behind the manager's back", cur.Name,
		"a caller mutated manager-owned state through New's return value")
	assert.Empty(t, cur.Messages, "a caller appended to the manager's own message slice")
}

func TestManager_LoadReturnsACopyNotTheLiveSession(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	created, err := m.New("openai", "gpt-4.1")
	require.NoError(t, err)

	loaded, err := m.Load(created.ID)
	require.NoError(t, err)
	loaded.Name = "mutated"

	cur := m.Current()
	require.NotNil(t, cur)
	assert.NotEqual(t, "mutated", cur.Name,
		"a caller mutated manager-owned state through Load's return value")
}

// A corrupt session file used to be skipped in silence, so it vanished from
// /resume — indistinguishable, from the user's chair, from a session that
// never existed. That is the wrong failure for the one command whose job is to
// find a conversation the user knows they had.
func TestManager_ListReportsUnreadableSessions(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	good, err := m.New("openai", "gpt-4.1")
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "0193b0de-dead-7000-8000-000000000001.json"),
		[]byte("{ not json"), 0o600))

	summaries, problems, err := m.ListWithProblems()
	require.NoError(t, err)

	// The readable one still lists: problems are reported alongside, never in
	// place of, the sessions that loaded.
	require.Len(t, summaries, 1)
	assert.Equal(t, good.ID, summaries[0].ID)

	require.Len(t, problems, 1, "the corrupt file was skipped silently")
	assert.Contains(t, problems[0], "0193b0de-dead-7000-8000-000000000001.json")

	// List keeps its old shape for callers that do not want them.
	plain, err := m.List()
	require.NoError(t, err)
	assert.Len(t, plain, 1)
}

// A file whose name disagrees with the id inside it would load differently
// depending on which spelling you used, so neither is offered without saying
// why.
func TestManager_ListReportsIDFilenameMismatch(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	created, err := m.New("openai", "gpt-4.1")
	require.NoError(t, err)

	data, err := os.ReadFile(filepath.Join(dir, created.ID+".json"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, "0193b0de-dead-7000-8000-000000000002.json"), data, 0o600))

	_, problems, err := m.ListWithProblems()
	require.NoError(t, err)
	require.NotEmpty(t, problems)
	joined := strings.Join(problems, "\n")
	assert.Contains(t, joined, "0193b0de-dead-7000-8000-000000000002.json")
	assert.Contains(t, joined, created.ID, "the message does not say which id the file actually holds")
}

// Two windows on the same chat used to both save successfully, and a reload kept
// only the second window's messages -- the first conversation vanished with no
// error anywhere. The stale writer must now be refused and the disk copy kept.
func TestManager_ConcurrentWriterCannotLoseMessages(t *testing.T) {
	dir := t.TempDir()
	first := NewManager(dir)
	s, err := first.New("openai", "gpt-4.1")
	require.NoError(t, err)

	second := NewManager(dir)
	_, err = second.Load(s.ID)
	require.NoError(t, err)

	require.NoError(t, first.AddMessage(provider.Message{Role: provider.RoleUser, Content: "from the first window"}))
	err = second.AddMessage(provider.Message{Role: provider.RoleUser, Content: "from the second window"})
	require.ErrorIs(t, err, ErrSessionChanged)

	reloaded, err := NewManager(dir).Load(s.ID)
	require.NoError(t, err)
	require.Len(t, reloaded.Messages, 1)
	assert.Equal(t, "from the first window", reloaded.Messages[0].Content)

	// Reloading the second window makes it the current writer again.
	_, err = second.Load(s.ID)
	require.NoError(t, err)
	require.NoError(t, second.AddMessage(provider.Message{Role: provider.RoleUser, Content: "after reload"}))
	reloaded, err = NewManager(dir).Load(s.ID)
	require.NoError(t, err)
	require.Len(t, reloaded.Messages, 2)
}

func TestManager_SimultaneousAppends(t *testing.T) {
	dir := t.TempDir()
	first, second := NewManager(dir), NewManager(dir)
	s, err := first.New("fake", "model")
	require.NoError(t, err)
	_, err = second.Load(s.ID)
	require.NoError(t, err)

	ready, start := make(chan struct{}, 2), make(chan struct{})
	results := make(chan error, 2)
	for label, m := range map[string]*Manager{"first": first, "second": second} {
		go func() {
			ready <- struct{}{}
			<-start
			results <- m.AddMessage(provider.Message{Role: provider.RoleUser, Content: label})
		}()
	}
	<-ready
	<-ready
	close(start)
	a, b := <-results, <-results
	if b == nil {
		a, b = b, a
	}
	require.NoError(t, a)
	require.ErrorIs(t, b, ErrSessionChanged)
	saved, err := NewManager(dir).Load(s.ID)
	require.NoError(t, err)
	require.Len(t, saved.Messages, 1)
	require.Equal(t, saved.Messages, append(first.Current().Messages, second.Current().Messages...))
}

func TestManager_SessionLockProtectsOnlyItsOwnChat(t *testing.T) {
	dir := t.TempDir()
	first, second := NewManager(dir), NewManager(dir)
	s, err := first.New("fake", "model")
	require.NoError(t, err)
	_, err = second.Load(s.ID)
	require.NoError(t, err)
	lock, err := first.lockRevision(s)
	require.NoError(t, err)
	t.Cleanup(func() { _ = lock.Close() })
	require.ErrorIs(t, second.Save(), ErrSessionChanged)
	require.ErrorIs(t, second.Delete(s.ID), ErrSessionChanged)
	other := NewManager(dir)
	_, err = other.New("fake", "model")
	require.NoError(t, err)
	require.NoError(t, other.Save())
	require.NoError(t, lock.Close())
	require.NoError(t, second.Save())
}

func TestManager_SameTimestampDifferentContent(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	s, err := m.New("fake", "model")
	require.NoError(t, err)
	// Simulate another writer preserving UpdatedAt, as a migration does.
	s.Name = "different"
	require.NoError(t, writeSessionFile(dir, s))
	require.ErrorIs(t, m.Save(), ErrSessionChanged)
	reloaded, err := m.Load(s.ID)
	require.NoError(t, err)
	require.Equal(t, "different", reloaded.Name)
}

func TestManager_StaleWritesPreserveConversation(t *testing.T) {
	for name, save := range map[string]func(*Manager) error{
		"replace": func(m *Manager) error { return m.ReplaceMessages(nil) },
		"capsule": func(m *Manager) error {
			return m.SetSpecialistCapsule(handoff.SpecialistCapsule{Intent: "repair"}, 4096)
		},
		"rename":   func(m *Manager) error { return m.Rename("old window") },
		"estimate": func(m *Manager) error { return m.RecordEstimatedContext(RequestContext{EstimatedInput: 5}) },
		"tokens":   func(m *Manager) error { return m.SetContextTokens(7) },
		"policy":   func(m *Manager) error { return m.SetMCPPolicy(MCPPolicy{Only: true}) },
		"compact": func(m *Manager) error {
			return m.ReplaceMessagesAfterCompaction([]provider.Message{{Role: provider.RoleUser, Content: "summary"}})
		},
		"rewind": func(m *Manager) error {
			s := m.Current()
			_, err := m.Rewind(s.ID, s.UpdatedAt, 0, "", nil)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			first, stale := NewManager(dir), NewManager(dir)
			s, err := first.New("fake", "model")
			require.NoError(t, err)
			require.NoError(t, first.AddMessage(provider.Message{Role: provider.RoleUser, Content: "start"}))
			before, err := stale.Load(s.ID)
			require.NoError(t, err)
			require.NoError(t, first.AddMessage(provider.Message{Role: provider.RoleUser, Content: "keep"}))
			require.ErrorIs(t, save(stale), ErrSessionChanged)
			require.Equal(t, before, stale.Current())
			saved, err := NewManager(dir).Load(s.ID)
			require.NoError(t, err)
			require.Equal(t, first.Current(), saved)
		})
	}
}

// A chat deleted underneath an open window is recreated from memory: refusing
// here would discard the only remaining copy of the conversation.
func TestManager_SaveRecreatesADeletedSession(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	s, err := m.New("openai", "gpt-4.1")
	require.NoError(t, err)
	require.NoError(t, os.Remove(filepath.Join(dir, s.ID+".json")))
	require.NoError(t, m.AddMessage(provider.Message{Role: provider.RoleUser, Content: "kept"}))
	reloaded, err := NewManager(dir).Load(s.ID)
	require.NoError(t, err)
	require.Len(t, reloaded.Messages, 1)
}

// The write must land as valid JSON, not merely under the right name. This is
// the part fsync protects across a crash; here it asserts the ordinary path
// still round-trips through the shared writer.
func TestManager_SaveRoundTrips(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	s, err := m.New("openai", "gpt-4.1")
	require.NoError(t, err)

	require.NoError(t, m.AddMessage(provider.Message{Role: provider.RoleUser, Content: "hello"}))

	reloaded, err := NewManager(dir).Load(s.ID)
	require.NoError(t, err)
	require.Len(t, reloaded.Messages, 1)
	assert.Equal(t, "hello", reloaded.Messages[0].Content)

	// No temp files left behind for the next List to trip over.
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		assert.False(t, strings.HasSuffix(e.Name(), ".tmp"), "left a temp file: %s", e.Name())
	}
}
