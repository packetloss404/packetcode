package workflow

import (
	"context"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/computers"
)

type remoteFixture struct {
	entries []computers.FileEntry
	data    map[string]string
	reads   []string
}

func (f *remoteFixture) Root() string       { return "/srv" }
func (f *remoteFixture) ComputerID() string { return "pc_remote" }
func (f *remoteFixture) ReadDir(context.Context, string) ([]computers.FileEntry, error) {
	return f.entries, nil
}
func (f *remoteFixture) ReadFile(_ context.Context, path string) ([]byte, error) {
	f.reads = append(f.reads, path)
	return []byte(f.data[path]), nil
}

func TestDiscoverRemoteScopedSnapshotAndReview(t *testing.T) {
	t.Setenv("PACKETCODE_HOME", t.TempDir())
	f := &remoteFixture{
		entries: []computers.FileEntry{
			{Name: "review.toml"}, {Name: "../escape.toml"}, {Name: "newline\n.toml"},
			{Name: "dir.toml", IsDir: true}, {Name: "link.toml", Mode: fs.ModeSymlink},
			{Name: "malformed.toml"},
		},
		data: map[string]string{
			".packetcode/workflows/review.toml": `schema_version = 1
name = "misleading"
[[phases]]
name = "check"
[[phases.steps]]
name = "look"
prompt = "check"
`,
			".packetcode/workflows/malformed.toml": "private fixture data",
		},
	}
	l, err := DiscoverRemote(t.Context(), f)
	require.NoError(t, err)
	require.Equal(t, []string{".packetcode/workflows/review.toml", ".packetcode/workflows/malformed.toml"}, f.reads)
	require.Contains(t, l.List(), "remote/review")
	local, err := l.Load("review")
	require.NoError(t, err)
	require.True(t, local.IsBuiltinReview())
	remote, err := l.Load("remote/review")
	require.NoError(t, err)
	require.False(t, remote.IsBuiltinReview())
	require.Equal(t, "remote/review", remote.Name)
	require.Len(t, remote.Stages, 1)
	require.Equal(t, []string{"check"}, remote.Stages[0].Phases)
	delete(f.data, ".packetcode/workflows/review.toml")
	_, err = l.Load("remote/review")
	require.NoError(t, err)
	_, err = l.Load("remote/malformed")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "private")
	_, err = l.Load("remote/../../review")
	require.Error(t, err)
}

func TestDiscoverRemoteBoundsBeforeAndAfterRead(t *testing.T) {
	f := &remoteFixture{entries: []computers.FileEntry{{Name: "big.toml", Size: maxRemoteSpecBytes + 1}}}
	l, err := DiscoverRemote(t.Context(), f)
	require.Error(t, err)
	require.Nil(t, l)
	require.Empty(t, f.reads)
	f.entries[0].Size = 1
	f.data = map[string]string{".packetcode/workflows/big.toml": string(make([]byte, maxRemoteSpecBytes+1))}
	l, err = DiscoverRemote(t.Context(), f)
	require.Error(t, err)
	require.Nil(t, l)
	require.Len(t, f.reads, 1)
}
