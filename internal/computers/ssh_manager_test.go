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
	probe                            func(context.Context) error
}

func (f *leaseFixture) Root() string { return f.root }
func (f *leaseFixture) checkRoot(ctx context.Context) error {
	f.checks++
	if f.probe != nil {
		return f.probe(ctx)
	}
	return f.checkErr
}
func (f *leaseFixture) Close() error { f.closes++; return nil }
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

func TestSSHManagerRetirementAbortsProbeWithoutRedial(t *testing.T) {
	for _, trigger := range []string{"close", "invalidate", "replace"} {
		t.Run(trigger, func(t *testing.T) {
			m, c, dials := leaseManager(t)
			b, err := m.Open(t.Context(), c, "/project")
			require.NoError(t, err)
			require.NoError(t, b.Close())
			f := (*dials)[0]
			started := make(chan context.Context, 1)
			release := make(chan struct{})
			f.probe = func(ctx context.Context) error {
				started <- ctx
				<-release
				return io.EOF
			}
			done := make(chan error, 1)
			go func() { _, err := m.Open(t.Context(), c, "/project"); done <- err }()
			probe := <-started
			want := 1
			switch trigger {
			case "close":
				m.Close()
			case "invalidate":
				m.Invalidate(c.ID)
			case "replace":
				changed := c
				changed.SSHHostFingerprint = "new"
				replacement, err := m.Open(t.Context(), changed, "/project")
				require.NoError(t, err)
				require.NoError(t, replacement.Close())
				want = 2
			}
			probeErr := probe.Err()
			count := f.closes
			close(release)
			require.ErrorIs(t, <-done, net.ErrClosed)
			require.ErrorIs(t, probeErr, context.Canceled)
			require.Equal(t, 1, count, "retirement must interrupt the blocked transport")
			require.Equal(t, 1, f.closes)
			require.Len(t, *dials, want, "no redial after retirement")
		})
	}
}

func TestSSHManagerRetirementCancelsDialAndRejectsLateSuccess(t *testing.T) {
	for _, reconnect := range []bool{false, true} {
		name := "initial dial"
		if reconnect {
			name = "replacement dial"
		}
		t.Run(name, func(t *testing.T) {
			m, c, dials := leaseManager(t)
			if reconnect {
				b, err := m.Open(t.Context(), c, "/project")
				require.NoError(t, err)
				require.NoError(t, b.Close())
				(*dials)[0].checkErr = io.EOF
			}
			started := make(chan context.Context, 1)
			release := make(chan struct{})
			late := &leaseFixture{root: "/project"}
			m.dial = func(ctx context.Context, _ Computer) (managedSSH, error) {
				started <- ctx
				<-release
				return late, nil
			}
			done := make(chan error, 1)
			go func() { _, err := m.Open(t.Context(), c, "/project"); done <- err }()
			dial := <-started
			m.Invalidate(c.ID)
			err := dial.Err()
			close(release)
			require.ErrorIs(t, <-done, net.ErrClosed)
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, 1, late.closes)
			require.Empty(t, m.active)
			if reconnect {
				require.Equal(t, 1, (*dials)[0].closes)
			}
		})
	}
}
