package computers

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/packetcode/packetcode/internal/testwait"
)

// Keep an actual SFTP request on the wire until the test releases it.
type pausedSFTP struct {
	sftp.FileLister
	sftp.FileWriter
	pause     func()
	started   chan struct{}
	dirClosed chan struct{}
}

type observedDirectory struct {
	sftp.ListerAt
	closed chan struct{}
}

func (d observedDirectory) Close() error {
	select {
	case d.closed <- struct{}{}:
	default:
	}
	return nil
}

func (s *pausedSFTP) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	list, err := s.FileLister.Filelist(r)
	if err != nil || r.Method != "List" {
		return list, err
	}
	s.pause()
	return observedDirectory{list, s.dirClosed}, nil
}

func (s *pausedSFTP) RealPath(name string) (string, error) {
	if name == "/slow" {
		s.pause()
	}
	return name, nil
}

func (s *pausedSFTP) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	writer, err := s.FileWriter.Filewrite(r)
	s.pause()
	return writer, err
}

func pausedBackend(t *testing.T) (*SSHBackend, *pausedSFTP, func()) {
	t.Helper()
	handlers := sftp.InMemHandler()
	started, resume := make(chan struct{}), make(chan struct{})
	pause := &pausedSFTP{
		FileLister: handlers.FileList, FileWriter: handlers.FilePut,
		started: started, dirClosed: make(chan struct{}, 1),
		pause: sync.OnceFunc(func() {
			close(started)
			<-resume
		}),
	}
	handlers.FileList, handlers.FilePut = pause, pause
	local, remote := net.Pipe()
	server := sftp.NewRequestServer(remote, handlers)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = server.Serve()
	}()
	client, err := sftp.NewClientPipe(local, local)
	require.NoError(t, err)
	b := &SSHBackend{root: "/", sftp: client, closed: make(chan struct{}), sftpSlot: make(chan struct{}, 1), setupSlots: make(chan struct{}, sshMaxPendingSetups)}
	release := sync.OnceFunc(func() { close(resume) })
	t.Cleanup(func() {
		release()
		_ = b.Close()
		_ = server.Close()
		<-stopped
	})
	return b, pause, release
}

func TestSSHBackendCancelStalledSFTP(t *testing.T) {
	for _, operation := range []string{"read", "write", "opendir"} {
		t.Run(operation, func(t *testing.T) {
			b, pause, release := pausedBackend(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			data := []byte("original")
			go func() {
				switch operation {
				case "write":
					done <- b.WriteFile(ctx, "target", data)
				case "opendir":
					_, err := b.ReadDir(ctx, ".")
					done <- err
				default:
					_, err := b.ReadFile(ctx, "slow")
					done <- err
				}
			}()
			select {
			case <-pause.started:
			case err := <-done:
				t.Fatalf("request returned before reaching server barrier: %v", err)
			case <-time.After(testwait.Timeout(time.Second)):
				t.Fatal("request did not reach server barrier")
			}
			cancel()
			select {
			case err := <-done:
				require.ErrorIs(t, err, context.Canceled)
			case <-time.After(testwait.Timeout(time.Second)):
				t.Fatal("canceled caller is still waiting for the server")
			}
			// The caller may now reuse its data. A late reply must not
			// publish the canceled write or leave a temporary file.
			clear(data)
			release()
			next, stop := context.WithTimeout(t.Context(), testwait.Timeout(time.Second))
			defer stop()
			if operation == "opendir" {
				select {
				case <-pause.dirClosed:
				case <-next.Done():
					t.Fatal("late OPENDIR handle was not closed")
				}
			}
			entries, err := b.ReadDir(next, ".")
			require.NoError(t, err)
			require.Empty(t, entries)
			require.NoError(t, b.WriteFile(next, "next", []byte("ok")))
			got, err := b.ReadFile(next, "next")
			require.NoError(t, err)
			require.Equal(t, "ok", string(got))
		})
	}
}

func TestSSHBackendCancelQueuedSFTP(t *testing.T) {
	b, pause, release := pausedBackend(t)
	done := make(chan error, 1)
	go func() {
		_, err := b.Resolve(t.Context(), "slow", false)
		done <- err
	}()
	select {
	case <-pause.started:
	case <-time.After(testwait.Timeout(time.Second)):
		t.Fatal("first request did not reach the server")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	queued := make(chan error, 1)
	go func() {
		_, err := b.ReadDir(ctx, ".")
		queued <- err
	}()
	select {
	case err := <-queued:
		require.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(testwait.Timeout(time.Second)):
		t.Fatal("canceled request is still queued")
	}
	// Command setup uses the same slot. A canceled command must never
	// open an SSH session or disrupt the request holding the slot.
	result, err := b.Execute(ctx, "unused", ".", io.Discard)
	require.NoError(t, err)
	require.Equal(t, -1, result.ExitCode)
	release()
	require.NoError(t, <-done)
}

// Cancel when the peer accepts a session, after cwd validation has finished.
type cancelOnOpen struct {
	ssh.Conn
	cancel context.CancelFunc
	ch     unusedChannel
}

func (c *cancelOnOpen) OpenChannel(string, []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	c.cancel()
	requests := make(chan *ssh.Request)
	close(requests)
	return &c.ch, requests, nil
}

func (*cancelOnOpen) Wait() error  { return nil }
func (*cancelOnOpen) Close() error { return nil }

type unusedChannel struct {
	ssh.Channel
	requested bool
	closed    chan struct{}
}

func (c *unusedChannel) SendRequest(string, bool, []byte) (bool, error) {
	c.requested = true
	return false, nil
}

func (c *unusedChannel) Close() error {
	close(c.closed)
	return nil
}

func TestSSHBackendCancelDuringSessionOpen(t *testing.T) {
	b, _, _ := pausedBackend(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	conn := &cancelOnOpen{cancel: cancel, ch: unusedChannel{closed: make(chan struct{})}}
	channels, requests := make(chan ssh.NewChannel), make(chan *ssh.Request)
	close(channels)
	close(requests)
	b.client = ssh.NewClient(conn, channels, requests)
	result, err := b.Execute(ctx, "unused", ".", io.Discard)
	require.NoError(t, err)
	require.Equal(t, -1, result.ExitCode)
	select {
	case <-conn.ch.closed:
		require.False(t, conn.ch.requested, "a request reached a canceled session")
	case <-time.After(testwait.Timeout(time.Second)):
		t.Fatal("unused session was not closed")
	}
}
