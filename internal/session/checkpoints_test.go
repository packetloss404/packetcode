package session

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/redact"
)

type checkpointFixture struct {
	t       *testing.T
	manager *Manager
	backups *BackupManager
	ctx     context.Context
	dir     string
}

func newCheckpoint(t *testing.T) *checkpointFixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	m := NewManager(t.TempDir())
	s, err := m.New("test", "test")
	require.NoError(t, err)
	b := NewBackupManager(t.TempDir(), s.ID)
	dir := t.TempDir()
	c := &checkpointFixture{t, m, b, WithFileCheckpoints(t.Context(), b, dir, redact.New("never-store-this")), dir}
	c.git("init", "-q")
	c.write("before.txt", "original")
	c.write("folder/more.txt", "other")
	c.write("x", "one")
	c.write(".gitignore", "cache/\nignored\n")
	c.git("add", ".")
	c.git("-c", "user.name=Test", "-c", "user.email=local@invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "base")
	return c
}

func (c *checkpointFixture) git(args ...string) string {
	c.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = c.dir
	out, err := cmd.CombinedOutput()
	require.NoError(c.t, err, string(out))
	return string(out)
}

func (c *checkpointFixture) path(name string) string { return filepath.Join(c.dir, name) }
func (c *checkpointFixture) write(name, data string) {
	c.t.Helper()
	require.NoError(c.t, os.MkdirAll(filepath.Dir(c.path(name)), 0700))
	require.NoError(c.t, os.WriteFile(c.path(name), []byte(data), 0600))
}
func (c *checkpointFixture) native(name, data string) {
	require.NoError(c.t, c.backups.Backup(c.path(name)))
	c.write(name, data)
	c.backups.RecordWrite(c.path(name), []byte(data))
}
func (c *checkpointFixture) turn(fn func()) Checkpoint {
	c.t.Helper()
	cur := c.manager.Current()
	finish := c.manager.BeginFileCheckpoint(c.ctx)
	require.NoError(c.t, c.manager.AddMessage(provider.Message{Role: provider.RoleUser, Content: "task"}))
	fn()
	finish()
	point, ok := c.backups.TurnCheckpoint(cur.ID, cur.Cache.CompactionGeneration, len(cur.Messages))
	require.True(c.t, ok)
	return point
}
func (c *checkpointFixture) shell(fn func()) { done := BeginShellCheckpoint(c.ctx); fn(); done() }
func (c *checkpointFixture) contents(name string) string {
	return string(mustReadRewind(c.t, c.path(name)))
}

func TestShellCheckpointRewindAndIndexIsolation(t *testing.T) {
	c := newCheckpoint(t)
	c.write("x", "staged")
	c.git("add", "x")
	c.write("x", "unstaged")
	index := c.contents(".git/index")
	head := c.contents(".git/HEAD")
	c.write("untracked", "keep this\n")
	point := c.turn(func() {
		c.native("x", "native first")
		c.shell(func() {
			c.write("x", "from shell\r\n")
			require.NoError(t, os.Rename(c.path("before.txt"), c.path("after file.txt")))
			require.NoError(t, os.Remove(c.path("folder/more.txt")))
			require.NoError(t, os.Remove(c.path("folder")))
			require.NoError(t, os.Remove(c.path("untracked")))
			c.write("only-new", "new")
		})
		c.write("editor", "outside command")
		c.native("x", "native last")
		c.shell(func() { c.write("x", "again") })
	})
	shell, incomplete := point.Coverage()
	require.True(t, shell)
	require.False(t, incomplete)
	require.Len(t, point.Paths(), 6)
	require.Len(t, c.backups.work.batches, 1)
	require.FileExists(t, filepath.Join(c.backups.work.batches[0].dir, "HEAD"))
	require.Equal(t, 2, c.backups.Depth())
	cur := c.manager.Current()
	_, err := c.manager.Rewind(cur.ID, cur.UpdatedAt, 0, c.dir, &point)
	require.NoError(t, err)
	require.Equal(t, index, c.contents(".git/index"))
	require.Equal(t, head, c.contents(".git/HEAD"))
	require.Equal(t, "original", c.contents("before.txt"))
	require.Equal(t, "other", c.contents("folder/more.txt"))
	require.Equal(t, "outside command", c.contents("editor"))
	require.Equal(t, "unstaged", c.contents("x"))
	require.Equal(t, "keep this\n", c.contents("untracked"))
	require.NoFileExists(t, c.path("only-new"))
	require.NoFileExists(t, c.path("after file.txt"))
}

func TestShellCheckpointPrivacyAndMissingFiles(t *testing.T) {
	c := newCheckpoint(t)
	c.write("ignored", "kept")
	c.write("cache/new", "kept")
	c.write(".env", "private")
	c.write("config.txt", "never-store-this")
	c.write("private.key", "material")
	c.write("local.txt", "token=do-not-store")
	c.write("strange file.txt", "before")
	c.git("add", "-f", ".env")
	point := c.turn(func() {
		c.shell(func() {
			c.write(".gitignore", "")
			for _, file := range []string{"ignored", "cache/new", ".env", "private.key", "local.txt", "config.txt", "strange file.txt"} {
				c.write(file, "after")
			}
		})
	})
	_, incomplete := point.Coverage()
	require.True(t, incomplete)
	require.ElementsMatch(t, []string{c.path(".gitignore"), c.path("strange file.txt")}, point.Paths())
	require.NoError(t, point.restore(c.manager.Current().ID, c.dir, func() error { return nil }))
	require.Equal(t, "after", c.contents("ignored"))
	require.Equal(t, "after", c.contents("cache/new"))
	require.Equal(t, "after", c.contents(".env"))
	require.Equal(t, "before", c.contents("strange file.txt"))
}

func TestShellCheckpointRejectDivergenceAndRollback(t *testing.T) {
	for _, which := range []string{"recreated", "external", "between", "corrupt", "save"} {
		t.Run(which, func(t *testing.T) {
			c := newCheckpoint(t)
			p := c.turn(func() {
				c.shell(func() {
					require.NoError(t, os.Remove(c.path("before.txt")))
					c.write("new", "new file")
					c.write("x", "shell")
				})
			})
			if which == "between" {
				c.write("x", "external")
				c.turn(func() { c.shell(func() { c.write("x", "shell") }) })
			}
			switch which {
			case "external":
				c.write("new", "outside")
			case "recreated":
				c.write("before.txt", "other")
			case "corrupt":
				require.NoError(t, os.RemoveAll(filepath.Join(c.backups.work.batches[0].dir, "objects")))
			}
			err := p.restore(c.manager.Current().ID, c.dir, func() error {
				require.Equal(t, "save", which)
				return errors.New("save failed")
			})
			require.Error(t, err)
			if which == "save" {
				require.ErrorContains(t, err, "save failed")
			}
			require.Equal(t, "shell", c.contents("x"))
			if which != "recreated" {
				require.NoFileExists(t, c.path("before.txt"))
			}
			if which != "external" {
				require.Equal(t, "new file", c.contents("new"))
			}
		})
	}
}

func TestShellCheckpointRetention(t *testing.T) {
	b := NewBackupManager(t.TempDir(), "example")
	cp := b.Checkpoint()
	d := t.TempDir()
	b.work.append(&shadowBatch{size: maxShadowBytes, dir: d})
	newer := b.Checkpoint()
	b.work.append(&shadowBatch{size: 1})
	require.False(t, cp.valid())
	require.True(t, newer.valid())
	require.NoDirExists(t, d)
	for range maxShadowCount {
		b.work.append(&shadowBatch{incomplete: true})
	}
	require.Len(t, b.work.batches, maxShadowCount)
	require.False(t, newer.valid())
}

func TestShellCheckpointExcludedRenamePreserved(t *testing.T) {
	c := newCheckpoint(t)
	c.write(".env", "local")
	cp := c.turn(func() {
		c.shell(func() { require.NoError(t, os.Rename(c.path(".env"), c.path("plain.txt"))) })
	})
	require.Empty(t, cp.Paths())
	_, partial := cp.Coverage()
	require.True(t, partial)
	require.Equal(t, "local", c.contents("plain.txt"))
}

func TestCheckpointReportCountsOncePerTurnWithoutEvictingEdits(t *testing.T) {
	c := newCheckpoint(t)
	c.write("ignored", "keep")
	c.write("cache/file", "keep")
	c.write(".env", "keep")
	c.write("secret.data", "never-store-this")
	c.write("large", "")
	require.NoError(t, os.Truncate(c.path("large"), maxCheckpointBytes+1))
	cp := c.turn(func() {
		c.native("x", "changed")
		c.shell(func() { c.write("secret.data", "changed") })
		c.shell(func() { c.write("x", "changed again") })
	})
	r := cp.Report()
	require.True(t, r.Available)
	require.True(t, r.Shell)
	require.Equal(t, []string{c.path("x")}, r.Paths)
	require.Equal(t, 5, r.Excluded)
	require.Equal(t, 2, r.Ignored)
	require.Equal(t, 2, r.Private)
	require.Equal(t, 1, r.Budget)
	require.Equal(t, 32<<20, r.ByteLimit)
	require.Equal(t, 10000, r.PathLimit)
	require.NotContains(t, r.Paths, "secret.data")
	next := c.turn(func() { c.shell(func() {}) })
	require.Equal(t, 4, next.Report().Excluded)
	require.Equal(t, 9, cp.Report().Excluded)
	require.Len(t, c.backups.work.batches, 1)
}

func TestCheckpointReportScanFailure(t *testing.T) {
	c := newCheckpoint(t)
	require.NoError(t, os.Rename(c.path(".git"), c.path("hidden")))
	cp := c.turn(func() {
		c.shell(func() { c.write("unknown", "new") })
	})
	r := cp.Report()
	require.Equal(t, 1, r.FailedScans)
	require.True(t, r.Incomplete)
	require.Empty(t, r.Paths)
	turn := new(commandCapture)
	turn.scanResult(nil, errCheckpointBudget)
	turn.scanResult(nil, errCheckpointPaths)
	require.Equal(t, 2, turn.budgetStops)
}
