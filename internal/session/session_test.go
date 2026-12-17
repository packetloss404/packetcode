package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestManager_NewAndSave(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)

	s, err := m.New("openai", "gpt-4.1")
	require.NoError(t, err)
	assert.NotEmpty(t, s.ID)
	assert.Equal(t, "untitled", s.Name)

	files, _ := os.ReadDir(dir)
	require.Len(t, files, 1)
	assert.Equal(t, s.ID+".json", files[0].Name())
}

func TestManager_RoundTrip(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	s, err := m.New("gemini", "gemini-2.5-pro")
	require.NoError(t, err)

	require.NoError(t, m.AddMessage(provider.Message{Role: provider.RoleUser, Content: "Refactor the auth middleware to JWT"}))
	require.NoError(t, m.AddMessage(provider.Message{Role: provider.RoleAssistant, Content: "Reading file..."}))

	m2 := NewManager(dir)
	loaded, err := m2.Load(s.ID)
	require.NoError(t, err)
	assert.Equal(t, s.ID, loaded.ID)
	require.Len(t, loaded.Messages, 2)
	assert.Equal(t, "refactor-the-auth-middleware-to-jwt", loaded.Name)
}

func TestManager_AddMessageSaveErrorDoesNotDuplicateOnRetry(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	created, err := m.New("subq", "subq-savant-1.4")
	require.NoError(t, err)
	blocked := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocked, nil, 0o600))
	m.dir = blocked

	msg := provider.Message{Role: provider.RoleUser, Content: "Keep one message"}
	require.Error(t, m.AddMessage(msg))
	assert.Empty(t, m.Current().Messages)
	assert.Equal(t, "untitled", m.Current().Name)
	m.dir = dir
	require.NoError(t, m.AddMessage(msg))
	saved, err := NewManager(dir).Load(created.ID)
	require.NoError(t, err)
	assert.Equal(t, []provider.Message{msg}, saved.Messages)
	assert.Equal(t, "keep-one-message", saved.Name)
}

func TestManager_SettersPreserveStateOnSaveError(t *testing.T) {
	for _, tt := range []struct {
		name   string
		update func(*Manager) error
	}{
		{"workspace", func(m *Manager) error { return m.BindWorkspace("pc_remote", "/srv/app", "identity") }},
		{"provider model", func(m *Manager) error { return m.SetProviderModel("openai", "gpt-5") }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := NewManager(t.TempDir())
			_, err := m.New("subq", "subq-savant-1.4")
			require.NoError(t, err)
			require.NoError(t, m.UpdateUsage(provider.Usage{InputTokens: 100, OutputTokens: 20}, 1, 2))
			before := m.Current()
			blocked := filepath.Join(t.TempDir(), "file")
			require.NoError(t, os.WriteFile(blocked, nil, 0o600))
			m.dir = blocked

			require.Error(t, tt.update(m))
			assert.Equal(t, before, m.Current())
		})
	}
}

func TestManager_MigratesLegacyToolResultProjectionWithoutLosingFullContent(t *testing.T) {
	dir := t.TempDir()
	large := strings.Repeat("界", 30_000)
	legacy := Session{
		ID:        "legacy-session",
		Name:      "legacy",
		CreatedAt: time.Unix(1, 0).UTC(),
		UpdatedAt: time.Unix(2, 0).UTC(),
		Provider:  "sugar",
		Model:     "sugar/conduit",
		Messages:  []provider.Message{{Role: provider.RoleTool, ToolCallID: "call-1", Name: "read", Content: large}},
	}
	data, err := json.MarshalIndent(legacy, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, legacy.ID+".json"), data, 0o600))

	manager := NewManager(dir)
	loaded, err := manager.Load(legacy.ID)
	require.NoError(t, err)
	assert.Equal(t, currentFormatVersion, loaded.FormatVersion)
	require.Len(t, loaded.Messages, 1)
	assert.Equal(t, large, loaded.Messages[0].Content)
	assert.Contains(t, loaded.Messages[0].ModelContent, "tool result truncated")
	assert.True(t, utf8.ValidString(loaded.Messages[0].ModelContent))
	assert.Equal(t, legacy.UpdatedAt, loaded.UpdatedAt, "migration must not make a legacy session appear newly active")

	projected := ModelMessages(loaded.Messages)
	assert.Equal(t, loaded.Messages[0].ModelContent, projected[0].Content)
	assert.Empty(t, projected[0].ModelContent)

	reloaded, err := NewManager(dir).Load(legacy.ID)
	require.NoError(t, err)
	assert.Equal(t, loaded.Messages[0].ModelContent, reloaded.Messages[0].ModelContent)
}

func TestManager_ModelProjectionLimitIsConfigurableForNewResults(t *testing.T) {
	content := strings.Repeat("x", 40_000)
	low := NewManagerWithModelToolResultLimit(filepath.Join(t.TempDir(), "low"), 16*1024)
	_, err := low.New("sugar", "sugar/conduit")
	require.NoError(t, err)
	require.NoError(t, low.AddMessage(provider.Message{Role: provider.RoleTool, Content: content}))
	assert.NotEmpty(t, low.Current().Messages[0].ModelContent)
	assert.Equal(t, content, low.Current().Messages[0].Content)

	high := NewManagerWithModelToolResultLimit(filepath.Join(t.TempDir(), "high"), 128*1024)
	_, err = high.New("sugar", "sugar/conduit")
	require.NoError(t, err)
	require.NoError(t, high.AddMessage(provider.Message{Role: provider.RoleTool, Content: content}))
	assert.Empty(t, high.Current().Messages[0].ModelContent)
	assert.Equal(t, content, ModelMessages(high.Current().Messages)[0].Content)
}

func TestManager_CompactionGenerationPersistsAcrossResume(t *testing.T) {
	dir := t.TempDir()
	manager := NewManager(dir)
	created, err := manager.New("sugar", "sugar/conduit")
	require.NoError(t, err)
	require.NoError(t, manager.ReplaceMessagesAfterCompaction([]provider.Message{{Role: provider.RoleAssistant, Content: "summary"}}))

	current := manager.Current()
	require.NotNil(t, current)
	assert.Equal(t, created.ID, current.ID)
	assert.Equal(t, 1, current.Cache.CompactionGeneration)

	reloaded, err := NewManager(dir).Load(created.ID)
	require.NoError(t, err)
	assert.Equal(t, created.ID, reloaded.ID)
	assert.Equal(t, 1, reloaded.Cache.CompactionGeneration)

	reloadManager := NewManager(dir)
	_, err = reloadManager.Load(created.ID)
	require.NoError(t, err)
	require.NoError(t, reloadManager.ReplaceMessages([]provider.Message{{Role: provider.RoleAssistant, Content: "ordinary replacement"}}))
	assert.Equal(t, 1, reloadManager.Current().Cache.CompactionGeneration, "ordinary replacement is not a compaction")
}

func TestManager_UpdateUsageComputesCost(t *testing.T) {
	m := NewManager(t.TempDir())
	_, err := m.New("openai", "gpt-4.1")
	require.NoError(t, err)

	require.NoError(t, m.UpdateUsage(provider.Usage{InputTokens: 1_000_000, OutputTokens: 500_000}, 2.00, 8.00))
	got := m.Current()
	assert.InDelta(t, 6.00, got.Cost.TotalUSD, 1e-9, "cost = 1M*$2/M + 0.5M*$8/M")
}

func TestManager_SetContextTokensDoesNotChangeTotals(t *testing.T) {
	m := NewManager(t.TempDir())
	_, err := m.New("fake", "model")
	require.NoError(t, err)
	if err := m.SetContextTokens(1234); err != nil {
		t.Fatal(err)
	}
	got := m.Current().TokenUsage
	assert.Equal(t, 1234, got.ContextTokens)
	assert.Zero(t, got.TotalInput)
	assert.Zero(t, got.TotalOutput)
}

func TestManager_ContextTokensTracksCurrentNotCumulative(t *testing.T) {
	m := NewManager(t.TempDir())
	_, err := m.New("openai", "gpt-4.1")
	require.NoError(t, err)

	// Three turns; each request reports its full (growing) prompt size.
	require.NoError(t, m.UpdateUsage(provider.Usage{InputTokens: 1000, OutputTokens: 200}, 1, 1))
	require.NoError(t, m.UpdateUsage(provider.Usage{InputTokens: 1800, OutputTokens: 300}, 1, 1))
	require.NoError(t, m.UpdateUsage(provider.Usage{InputTokens: 2500, OutputTokens: 400}, 1, 1))

	got := m.Current()
	// TotalInput accumulates (for cost); ContextTokens is just the latest
	// request's prompt + completion (current occupancy).
	assert.Equal(t, 5300, got.TokenUsage.TotalInput, "cumulative input")
	assert.Equal(t, 2900, got.TokenUsage.ContextTokens, "current occupancy = last 2500+400")

	// A usage report without input tokens must not zero the gauge.
	require.NoError(t, m.UpdateUsage(provider.Usage{InputTokens: 0, OutputTokens: 50}, 1, 1))
	assert.Equal(t, 2900, m.Current().TokenUsage.ContextTokens, "missing input tokens leaves gauge intact")
}

func TestManager_ListSortsNewestFirst(t *testing.T) {
	dir := t.TempDir()
	m1 := NewManager(dir)
	s1, _ := m1.New("openai", "gpt-4.1")
	require.NoError(t, m1.AddMessage(provider.Message{Role: provider.RoleUser, Content: "first"}))

	m2 := NewManager(dir)
	s2, _ := m2.New("gemini", "gemini-2.5-pro")
	require.NoError(t, m2.AddMessage(provider.Message{Role: provider.RoleUser, Content: "second"}))

	listings, err := m2.List()
	require.NoError(t, err)
	require.Len(t, listings, 2)
	// Most recently updated session should be first.
	assert.Equal(t, s2.ID, listings[0].ID)
	assert.Equal(t, s1.ID, listings[1].ID)
	assert.Equal(t, 1, listings[0].MessageCount)
}

func TestManager_ListIncludesUsageSummary(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	s, err := m.New("openai", "gpt-4.1")
	require.NoError(t, err)
	require.NoError(t, m.AddMessage(provider.Message{Role: provider.RoleUser, Content: "hello"}))
	require.NoError(t, m.UpdateUsage(provider.Usage{InputTokens: 1000, OutputTokens: 500}, 2, 8))

	listings, err := m.List()
	require.NoError(t, err)
	require.Len(t, listings, 1)
	assert.Equal(t, s.ID, listings[0].ID)
	assert.Equal(t, 1, listings[0].MessageCount)
	assert.Equal(t, 1000, listings[0].TokenUsage.TotalInput)
	assert.Equal(t, 500, listings[0].TokenUsage.TotalOutput)
	assert.InDelta(t, 0.006, listings[0].Cost.TotalUSD, 1e-9)
}

func TestManager_ListIncludesWorkingDir(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	_, err := m.New("openai", "gpt-4.1")
	require.NoError(t, err)
	require.NoError(t, m.BindWorkspace("", filepath.Join("d:", "projects", "demo")))

	listings, err := m.List()
	require.NoError(t, err)
	require.Len(t, listings, 1)
	assert.Equal(t, filepath.Join("d:", "projects", "demo"), listings[0].WorkingDir)
}

func TestManager_ResolveID(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	s, err := m.New("openai", "gpt-4.1")
	require.NoError(t, err)

	got, err := m.ResolveID(s.ID)
	require.NoError(t, err)
	assert.Equal(t, s.ID, got)

	got, err = m.ResolveID(s.ID[:8])
	require.NoError(t, err)
	assert.Equal(t, s.ID, got)

	_, err = m.ResolveID(s.ID[:7])
	require.Error(t, err)
}

func TestManager_Delete(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	s, _ := m.New("openai", "gpt-4.1")
	require.NoError(t, m.Delete(s.ID))

	_, err := os.Stat(filepath.Join(dir, s.ID+".json"))
	assert.True(t, os.IsNotExist(err))
	assert.Nil(t, m.Current())
}

func TestSanitizeName(t *testing.T) {
	tests := map[string]string{
		"":                          "untitled",
		"   ":                       "untitled",
		"Refactor Auth Middleware!": "refactor-auth-middleware",
		"path/with/slashes":         "pathwithslashes",
		"already-slug-form":         "already-slug-form",
	}
	for input, want := range tests {
		assert.Equal(t, want, sanitizeName(input), input)
	}
}

func TestBackupManager_BackupAndUndoExistingFile(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "main.go")
	require.NoError(t, os.WriteFile(target, []byte("// original\n"), 0o644))

	bk := NewBackupManager(t.TempDir(), "session-1")
	require.NoError(t, bk.Backup(target))
	assert.Equal(t, 1, bk.Depth())

	require.NoError(t, os.WriteFile(target, []byte("// modified\n"), 0o644))

	restored, err := bk.Undo()
	require.NoError(t, err)
	assert.Equal(t, target, restored)
	assert.Equal(t, 0, bk.Depth())

	got, _ := os.ReadFile(target)
	assert.Equal(t, "// original\n", string(got))
}

func TestBackupManager_UndoCreateRemovesFile(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "fresh.txt")

	bk := NewBackupManager(t.TempDir(), "session-x")
	// File doesn't exist yet — record an entry.
	require.NoError(t, bk.Backup(target))

	require.NoError(t, os.WriteFile(target, []byte("new content"), 0o644))
	_, err := os.Stat(target)
	require.NoError(t, err)

	restored, err := bk.Undo()
	require.NoError(t, err)
	assert.Equal(t, target, restored)
	_, err = os.Stat(target)
	assert.True(t, os.IsNotExist(err), "undo of a creation should delete the file")
}

func TestBackupManager_StackOrder(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "a.txt")
	b := filepath.Join(root, "b.txt")
	require.NoError(t, os.WriteFile(a, []byte("A0"), 0o644))
	require.NoError(t, os.WriteFile(b, []byte("B0"), 0o644))

	bk := NewBackupManager(t.TempDir(), "s")
	require.NoError(t, bk.Backup(a))
	require.NoError(t, os.WriteFile(a, []byte("A1"), 0o644))
	require.NoError(t, bk.Backup(b))
	require.NoError(t, os.WriteFile(b, []byte("B1"), 0o644))

	// First undo restores the most recent backup (b).
	restored, err := bk.Undo()
	require.NoError(t, err)
	assert.Equal(t, b, restored)
	got, _ := os.ReadFile(b)
	assert.Equal(t, "B0", string(got))

	// Second undo restores a.
	restored, err = bk.Undo()
	require.NoError(t, err)
	assert.Equal(t, a, restored)
	got, _ = os.ReadFile(a)
	assert.Equal(t, "A0", string(got))

	// Stack empty.
	restored, err = bk.Undo()
	require.NoError(t, err)
	assert.Empty(t, restored)
}

func TestBackupManager_Cleanup(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "x.txt")
	require.NoError(t, os.WriteFile(target, []byte("data"), 0o644))

	backupsDir := t.TempDir()
	bk := NewBackupManager(backupsDir, "sess")
	require.NoError(t, bk.Backup(target))
	require.NoError(t, bk.Cleanup())
	assert.Equal(t, 0, bk.Depth())

	_, err := os.Stat(filepath.Join(backupsDir, "sess"))
	assert.True(t, os.IsNotExist(err))
}

func TestBackupManager_UndoPopsOnlyAfterSuccessfulDelete(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "fresh")

	bk := NewBackupManager(t.TempDir(), "session-x")
	require.NoError(t, bk.Backup(target))
	require.NoError(t, os.Mkdir(target, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(target, "child.txt"), []byte("x"), 0o644))

	_, err := bk.Undo()
	require.Error(t, err)
	assert.Equal(t, 1, bk.Depth())

	require.NoError(t, os.Remove(filepath.Join(target, "child.txt")))
	restored, err := bk.Undo()
	require.NoError(t, err)
	assert.Equal(t, target, restored)
	assert.Equal(t, 0, bk.Depth())
}

func TestBackupManager_RollbackBackupRemovesPendingEntry(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "main.go")
	require.NoError(t, os.WriteFile(target, []byte("old"), 0o644))

	bk := NewBackupManager(t.TempDir(), "session-rollback")
	require.NoError(t, bk.Backup(target))
	assert.Equal(t, 1, bk.Depth())
	require.NoError(t, bk.RollbackBackup(target))
	assert.Equal(t, 0, bk.Depth())

	restored, err := bk.Undo()
	require.NoError(t, err)
	assert.Empty(t, restored)
}

func TestBackupManager_RollbackBackupIgnoresNonLastEntry(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "a.txt")
	b := filepath.Join(root, "b.txt")
	require.NoError(t, os.WriteFile(a, []byte("a"), 0o644))
	require.NoError(t, os.WriteFile(b, []byte("b"), 0o644))

	bk := NewBackupManager(t.TempDir(), "session-rollback-order")
	require.NoError(t, bk.Backup(a))
	require.NoError(t, bk.Backup(b))
	require.NoError(t, bk.RollbackBackup(a))
	assert.Equal(t, 2, bk.Depth())
}

func TestBackupManager_UndoRestoresMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod permissions are not reliable on Windows")
	}
	root := t.TempDir()
	target := filepath.Join(root, "script.sh")
	require.NoError(t, os.WriteFile(target, []byte("old"), 0o755))

	bk := NewBackupManager(t.TempDir(), "session-mode")
	require.NoError(t, bk.Backup(target))
	require.NoError(t, os.WriteFile(target, []byte("new"), 0o600))

	_, err := bk.Undo()
	require.NoError(t, err)
	info, err := os.Stat(target)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())
}

func TestManager_LoadRejectsTraversalID(t *testing.T) {
	m := NewManager(t.TempDir())
	_, err := m.Load(filepath.Join("..", "escape"))
	require.Error(t, err)
}

func TestManager_LoadRejectsDecodedTraversalID(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	path := filepath.Join(dir, "safe.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"id":"../escape","name":"x","messages":[]}`), 0o600))

	_, err := m.Load("safe")
	require.Error(t, err)
	assert.Nil(t, m.Current())
}

func TestManager_LoadRejectsDecodedIDMismatch(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	path := filepath.Join(dir, "safe.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"id":"other","name":"x","messages":[]}`), 0o600))

	_, err := m.Load("safe")
	require.Error(t, err)
	assert.Nil(t, m.Current())
}

func TestManager_SaveRejectsUnsafeCurrentID(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	m.current = &Session{ID: filepath.Join("..", "escape"), Name: "x"}

	err := m.Save()
	require.Error(t, err)

	_, statErr := os.Stat(filepath.Join(dir, "..", "escape.json"))
	assert.True(t, os.IsNotExist(statErr))
}

func TestManager_ListSkipsUnsafeDecodedIDs(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "safe.json"), []byte(`{"id":"safe","name":"safe","messages":[]}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "bad.json"), []byte(`{"id":"../escape","name":"bad","messages":[]}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mismatch.json"), []byte(`{"id":"other","name":"bad","messages":[]}`), 0o600))

	got, err := m.List()
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "safe", got[0].ID)
}

func TestManager_DeleteRejectsTraversalID(t *testing.T) {
	m := NewManager(t.TempDir())
	err := m.Delete(filepath.Join("..", "escape"))
	require.Error(t, err)
}

func TestBackupManager_RejectsInitialTraversalSessionID(t *testing.T) {
	root := t.TempDir()
	backupsDir := filepath.Join(root, "backups")
	target := filepath.Join(root, "target.txt")
	require.NoError(t, os.WriteFile(target, []byte("data"), 0o600))

	bk := NewBackupManager(backupsDir, filepath.Join("..", "escape"))
	require.Error(t, bk.Backup(target))

	_, err := os.Stat(filepath.Join(root, "escape"))
	assert.True(t, os.IsNotExist(err))
}

func TestBackupManager_SwitchSessionRejectsTraversalAndKeepsRoot(t *testing.T) {
	root := t.TempDir()
	backupsDir := filepath.Join(root, "backups")
	target := filepath.Join(root, "target.txt")
	require.NoError(t, os.WriteFile(target, []byte("data"), 0o600))

	bk := NewBackupManager(backupsDir, "safe")
	require.Error(t, bk.SwitchSession(filepath.Join("..", "escape")))
	require.NoError(t, bk.Backup(target))

	entries, err := os.ReadDir(filepath.Join(backupsDir, "safe"))
	require.NoError(t, err)
	assert.NotEmpty(t, entries)
	_, err = os.Stat(filepath.Join(root, "escape"))
	assert.True(t, os.IsNotExist(err))
}

func TestBackupManager_CleanupSessionRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	backupsDir := filepath.Join(root, "backups")
	outside := filepath.Join(root, "escape")
	require.NoError(t, os.MkdirAll(outside, 0o700))

	bk := NewBackupManager(backupsDir, "safe")
	require.Error(t, bk.CleanupSession(filepath.Join("..", "escape")))

	_, err := os.Stat(outside)
	require.NoError(t, err)
}

func TestManagerBindWorkspacePersistsRemoteIdentity(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	created, err := m.New("minimax", "MiniMax-M3")
	require.NoError(t, err)
	require.NoError(t, m.BindWorkspace("pc_production", "/srv/app", "pcws_sha256:approved"))

	reloaded := NewManager(dir)
	s, err := reloaded.Load(created.ID)
	require.NoError(t, err)
	assert.Equal(t, "pc_production", s.ComputerID)
	assert.Equal(t, "/srv/app", s.WorkingDir)
	assert.Equal(t, "pcws_sha256:approved", s.WorkspaceIdentity)
}

func TestValidateWorkspaceRefusesCrossComputerResume(t *testing.T) {
	remote := &Session{ID: "remote", ComputerID: "pc_production", WorkingDir: "/srv/app", WorkspaceIdentity: "pcws_sha256:approved"}
	require.NoError(t, ValidateWorkspace(remote, "pc_production", "/srv/app", "pcws_sha256:approved"))
	require.Error(t, ValidateWorkspace(remote, "pc_staging", "/srv/app"))
	require.Error(t, ValidateWorkspace(remote, "", ""))
	require.Error(t, ValidateWorkspace(remote, "pc_production", "/srv/app", "pcws_sha256:replacement"))
	require.Error(t, ValidateWorkspace(remote, "pc_production", "/srv/app"))

	legacyLocal := &Session{ID: "local"}
	require.NoError(t, ValidateWorkspace(legacyLocal, "", ""))
	require.Error(t, ValidateWorkspace(legacyLocal, "pc_production", "/srv/app"))

	legacyRemote := &Session{ID: "legacy", ComputerID: "pc_production", WorkingDir: "/srv/app"}
	require.NoError(t, ValidateWorkspace(legacyRemote, "pc_production", "/srv/app", "pcws_sha256:new"))
}

// TestManager_UpdateUsageCacheFieldsAreSubsets pins the invariant the whole
// cache-plumbing change rests on: provider.Usage reports InputTokens
// inclusive of cached input, so the cache counters accumulate alongside
// TotalInput and are never added into it. If they were, cost would be
// overstated by the cached amount on every turn.
func TestManager_UpdateUsageCacheFieldsAreSubsets(t *testing.T) {
	m := NewManager(t.TempDir())
	_, err := m.New("anthropic", "claude-sonnet-4")
	require.NoError(t, err)

	require.NoError(t, m.UpdateUsage(provider.Usage{
		InputTokens:              1000,
		OutputTokens:             100,
		CacheCreationInputTokens: 200,
		CacheReadInputTokens:     700,
	}, 1, 1))
	require.NoError(t, m.UpdateUsage(provider.Usage{
		InputTokens:              1500,
		OutputTokens:             150,
		CacheCreationInputTokens: 0,
		CacheReadInputTokens:     1400,
	}, 1, 1))

	got := m.Current().TokenUsage
	assert.Equal(t, 2500, got.TotalInput, "cache counts must not inflate the input total")
	assert.Equal(t, 250, got.TotalOutput)
	assert.Equal(t, 200, got.TotalCacheCreation, "cumulative cache writes")
	assert.Equal(t, 2100, got.TotalCacheRead, "cumulative cache reads")
	assert.LessOrEqual(t, got.TotalCacheCreation+got.TotalCacheRead, got.TotalInput)

	// Cost has two things to get right here, and this assertion used to encode
	// only the first. Adding the subsets into the total would bill 2500+2300 =
	// 4800 input tokens; billing them all at the fresh rate would charge 2500.
	// Both are wrong. With reads at a tenth and writes at par: 200 fresh + 2100
	// read + 200 written = 200 + 210 + 200 = 610 effective input tokens.
	wantCost := (200.0 + 2100.0*provider.CacheReadMultiplier +
		200.0*provider.CacheWriteMultiplier + 250.0) / 1_000_000
	assert.InDelta(t, wantCost, m.Current().Cost.TotalUSD, 1e-12)
	assert.Less(t, m.Current().Cost.TotalUSD, (2500.0+250.0)/1_000_000,
		"cached input must cost less than fresh input")

	// The context-scoped split describes the last request only, so it tracks
	// ContextTokens rather than accumulating.
	assert.Equal(t, 1650, got.ContextTokens)
	assert.Equal(t, 0, got.ContextCacheCreation)
	assert.Equal(t, 1400, got.ContextCacheRead)
	assert.LessOrEqual(t, got.ContextCacheCreation+got.ContextCacheRead, got.ContextTokens)
}

// TestManager_SetContextTokensClearsCacheSplit covers the /compact path:
// SetContextTokens installs a locally estimated occupancy for a prompt no
// provider has priced, so a stale cache split left behind would describe a
// prompt that no longer exists — and could exceed the new total.
func TestManager_SetContextTokensClearsCacheSplit(t *testing.T) {
	m := NewManager(t.TempDir())
	_, err := m.New("anthropic", "claude-sonnet-4")
	require.NoError(t, err)

	require.NoError(t, m.UpdateUsage(provider.Usage{
		InputTokens:          9000,
		OutputTokens:         100,
		CacheReadInputTokens: 8000,
	}, 1, 1))
	require.NoError(t, m.SetContextTokens(1200))

	got := m.Current().TokenUsage
	assert.Equal(t, 1200, got.ContextTokens)
	assert.Zero(t, got.ContextCacheRead, "stale split must not survive a compaction estimate")
	assert.Zero(t, got.ContextCacheCreation)
	// Cumulative billing history is untouched.
	assert.Equal(t, 8000, got.TotalCacheRead)
}

// TestManager_LoadSessionWithoutCacheFields confirms sessions written before
// cache plumbing still load: the absent JSON fields decode as zero rather
// than failing the unmarshal or poisoning the totals.
func TestManager_LoadSessionWithoutCacheFields(t *testing.T) {
	dir := t.TempDir()
	legacy := `{
	  "id": "legacy-session",
	  "name": "old",
	  "provider": "openai",
	  "model": "gpt-4.1",
	  "token_usage": {"total_input": 5000, "total_output": 700, "context_tokens": 1200},
	  "cost": {"total_usd": 0.25}
	}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "legacy-session.json"), []byte(legacy), 0o600))

	m := NewManager(dir)
	s, err := m.Load("legacy-session")
	require.NoError(t, err)
	assert.Equal(t, 5000, s.TokenUsage.TotalInput)
	assert.Equal(t, 1200, s.TokenUsage.ContextTokens)
	assert.Zero(t, s.TokenUsage.TotalCacheCreation)
	assert.Zero(t, s.TokenUsage.TotalCacheRead)
	assert.Zero(t, s.TokenUsage.ContextCacheCreation)
	assert.Zero(t, s.TokenUsage.ContextCacheRead)

	// A later usage report starts the cache counters from zero, not from junk.
	require.NoError(t, m.UpdateUsage(provider.Usage{
		InputTokens: 100, OutputTokens: 10, CacheReadInputTokens: 60,
	}, 1, 1))
	assert.Equal(t, 60, m.Current().TokenUsage.TotalCacheRead)
}

// The cost a user actually sees, end to end.
//
// A session running mostly on cache hits reported roughly six times its real
// spend, because the running total multiplied cache-inclusive input by the
// full rate. The counts were already recorded; only the arithmetic was wrong.
func TestUpdateUsage_DoesNotBillCachedInputAtTheFullRate(t *testing.T) {
	m := NewManager(t.TempDir())
	if _, err := m.New("openai", "gpt-5.6-sol"); err != nil {
		t.Fatalf("New: %v", err)
	}
	// 10,000 input of which 9,000 came from cache, at $5/M in, $15/M out.
	require.NoError(t, m.UpdateUsage(provider.Usage{
		InputTokens:          10_000,
		OutputTokens:         1_000,
		CacheReadInputTokens: 9_000,
	}, 5.0, 15.0))

	cur := m.Current()
	// 1,000 fresh + 9,000 at a tenth = 1,900 effective input tokens.
	want := 1_900*5.0/1_000_000 + 1_000*15.0/1_000_000
	if diff := cur.Cost.TotalUSD - want; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("cost = %.8f, want %.8f (cached input billed as fresh?)", cur.Cost.TotalUSD, want)
	}

	naive := 10_000*5.0/1_000_000 + 1_000*15.0/1_000_000
	if cur.Cost.TotalUSD >= naive {
		t.Fatalf("cost %.8f is not below the uncached figure %.8f", cur.Cost.TotalUSD, naive)
	}
}

// A provider that charges a premium to write the cache is honoured, so the
// correction cannot silently understate the other direction.
func TestUpdateUsage_HonoursConfiguredCacheMultipliers(t *testing.T) {
	m := NewManager(t.TempDir())
	if _, err := m.New("anthropic", "claude"); err != nil {
		t.Fatalf("New: %v", err)
	}
	m.SetCacheMultipliers(0.10, 1.25)
	require.NoError(t, m.UpdateUsage(provider.Usage{
		InputTokens:              1_000,
		CacheReadInputTokens:     600,
		CacheCreationInputTokens: 200,
	}, 1.0, 0))

	// 200 fresh + 600 at 0.10 + 200 at 1.25 = 510 effective.
	want := 510 * 1.0 / 1_000_000
	if diff := m.Current().Cost.TotalUSD - want; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("cost = %.10f, want %.10f", m.Current().Cost.TotalUSD, want)
	}
}
