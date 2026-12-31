package computers

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"

	"github.com/stretchr/testify/require"
)

// Scripted transport only. These tests never load an identity or dial SSH.
type leaseFixture struct {
	RuntimeBackend
	root                             string
	checkErr, opErr                  error
	checks, closes, writes, commands int
	started, release                 chan struct{}
}

func (f *leaseFixture) Root() string                    { return f.root }
func (f *leaseFixture) checkRoot(context.Context) error { f.checks++; return f.checkErr }
func (f *leaseFixture) Close() error                    { f.closes++; return nil }
func (f *leaseFixture) WriteFile(context.Context, string, []byte) error {
	f.writes++
	if f.started != nil {
		close(f.started)
		<-f.release
	}
	return f.opErr
}
func (f *leaseFixture) Execute(context.Context, string, string, io.Writer) (ExecResult, error) {
	f.commands++
	return ExecResult{}, f.opErr
}

func leaseManager(t *testing.T) (*SSHManager, Computer, *[]*leaseFixture) {
	m := NewSSHManager()
	t.Cleanup(m.Close)
	c := Computer{Kind: KindSSH, ID: "pc_test", ProjectRoots: []string{"/project"}, SSHHostFingerprint: "fixture"}
	var dials []*leaseFixture
	m.dial = func(_ context.Context, c Computer) (managedSSH, error) {
		b := &leaseFixture{root: c.ProjectRoots[0]}
		dials = append(dials, b)
		return b, nil
	}
	return m, c, &dials
}

func TestSSHManagerExclusiveLeasesAndFreshPreflight(t *testing.T) {
	m, c, dials := leaseManager(t)
	open := func(dir string) RuntimeBackend {
		b, err := m.Open(t.Context(), c, dir)
		require.NoError(t, err)
		return b
	}
	a, b := open("/project"), open("/project")
	require.Len(t, *dials, 2)
	require.NoError(t, a.Close())
	d := open("/project")
	require.Len(t, *dials, 2)
	require.Equal(t, 1, (*dials)[0].checks)
	require.ErrorIs(t, a.WriteFile(t.Context(), "x", nil), net.ErrClosed)
	require.Zero(t, (*dials)[0].writes)
	require.NoError(t, d.Close())
	require.NoError(t, b.Close())
	require.Equal(t, 1, (*dials)[1].closes)
	(*dials)[0].checkErr = io.EOF
	e := open("/project")
	require.Len(t, *dials, 3)
	require.Equal(t, 1, (*dials)[0].closes)
	require.NoError(t, e.Close())
	f := open("/worktree")
	require.Equal(t, "/worktree", f.Root())
	require.Len(t, *dials, 4)
	m.Close()
	for _, dial := range *dials {
		require.Equal(t, 1, dial.closes)
	}
	_, err := m.Open(t.Context(), c, "/project")
	require.ErrorIs(t, err, net.ErrClosed)
}

func TestSSHManagerNoReplayAfterLostReply(t *testing.T) {
	m, c, dials := leaseManager(t)
	lost := errors.New("lost reply")
	for i := range 2 {
		b, err := m.Open(t.Context(), c, "/project")
		require.NoError(t, err)
		require.Len(t, *dials, i+1)
		f := (*dials)[i]
		f.opErr = lost
		if i == 0 {
			err = b.WriteFile(t.Context(), "file", nil)
		} else {
			_, err = b.Execute(t.Context(), "operation", "", io.Discard)
		}
		require.ErrorIs(t, err, lost)
		require.Equal(t, 1, f.writes+f.commands)
		require.NoError(t, b.Close())
		require.Equal(t, 1, f.closes)
		require.Len(t, *dials, i+1)
	}
}

func TestSSHManagerRetiresOldGenerationAfterChangeBack(t *testing.T) {
	m, c, dials := leaseManager(t)
	first, err := m.Open(t.Context(), c, "/project")
	require.NoError(t, err)
	next := c
	next.SSHHostFingerprint = "different"
	second, err := m.Open(t.Context(), next, "/project")
	require.NoError(t, err)
	require.NoError(t, second.Close())
	third, err := m.Open(t.Context(), c, "/project")
	require.NoError(t, err)
	require.Len(t, *dials, 3)
	require.NoError(t, first.Close())
	require.Equal(t, 1, (*dials)[0].closes)
	require.Equal(t, 1, (*dials)[1].closes)
	require.NoError(t, third.Close())
	m.Invalidate(c.ID)
	require.Equal(t, 1, (*dials)[2].closes)
}

func TestSSHManagerRetiresInterruptedLease(t *testing.T) {
	m, c, dials := leaseManager(t)
	b, err := m.Open(t.Context(), c, "/project")
	require.NoError(t, err)
	f := (*dials)[0]
	f.started, f.release = make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- b.WriteFile(t.Context(), "x", nil) }()
	<-f.started
	require.NoError(t, b.Close())
	require.Equal(t, 1, f.closes)
	close(f.release)
	require.NoError(t, <-done)
	_, err = m.Open(t.Context(), c, "/project")
	require.NoError(t, err)
	require.Len(t, *dials, 2)
}
