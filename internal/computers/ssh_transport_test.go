package computers

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/packetcode/packetcode/internal/testwait"
)

// Use a pinned loopback peer and ephemeral keys. The test controls each
// channel acceptance and exec reply. The server never runs a shell.
type sshPeer struct {
	*ssh.ServerConn
	channels <-chan ssh.NewChannel
	files    sftp.Handlers
	ready    <-chan connectResult
	cancel   context.CancelFunc
}

type connectResult struct {
	backend *SSHBackend
	err     error
}

func receiveSSH[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v, ok := <-ch:
		require.True(t, ok, "unexpected SSH channel closure")
		return v
	case <-time.After(testwait.Timeout(time.Second)):
		t.Fatal("timed out waiting for SSH peer")
		var zero T
		return zero
	}
}

func newSSHPeer(t *testing.T) *sshPeer {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("SSH_AUTH_SOCK", filepath.Join(dir, "no-agent"))
	_, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	key, err := ssh.MarshalPrivateKey(private, "")
	require.NoError(t, err)
	identity := filepath.Join(dir, "identity")
	require.NoError(t, os.WriteFile(identity, pem.EncodeToMemory(key), 0600))
	user, err := ssh.NewSignerFromKey(private)
	require.NoError(t, err)
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	host, err := ssh.NewSignerFromKey(hostKey)
	require.NoError(t, err)
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if !bytes.Equal(key.Marshal(), user.PublicKey().Marshal()) {
				return nil, os.ErrPermission
			}
			return nil, nil
		},
	}
	cfg.AddHostKey(host)
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer ln.Close()
	require.NoError(t, ln.SetDeadline(time.Now().Add(testwait.Timeout(time.Second))))
	computer := Computer{
		Kind: KindSSH, Name: "loopback", SSHUser: "tester", SSHHost: "127.0.0.1",
		SSHPort: ln.Addr().(*net.TCPAddr).Port, SSHHostFingerprint: ssh.FingerprintSHA256(host.PublicKey()),
		SSHIdentityFile: identity, ProjectRoots: []string{"/"},
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	ready := make(chan connectResult, 1)
	go func() {
		b, err := NewSSHBackend(ctx, computer)
		ready <- connectResult{b, err}
	}()
	raw, err := ln.Accept()
	require.NoError(t, err)
	t.Cleanup(func() { _ = raw.Close() })
	require.NoError(t, raw.SetDeadline(time.Now().Add(testwait.Timeout(time.Second))))
	conn, chans, reqs, err := ssh.NewServerConn(raw, cfg)
	require.NoError(t, err)
	require.NoError(t, raw.SetDeadline(time.Time{}))
	go ssh.DiscardRequests(reqs)
	return &sshPeer{conn, chans, sftp.InMemHandler(), ready, cancel}
}

func (p *sshPeer) backend(t *testing.T) *SSHBackend {
	t.Helper()
	ch, reqs, err := receiveSSH(t, p.channels).Accept()
	require.NoError(t, err)
	req := receiveSSH(t, reqs)
	require.Equal(t, "subsystem", req.Type)
	require.NoError(t, req.Reply(true, nil))
	go ssh.DiscardRequests(reqs)
	server := sftp.NewRequestServer(ch, p.files)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = server.Serve()
	}()
	t.Cleanup(func() {
		_ = p.Close()
		select {
		case <-stopped:
		case <-time.After(testwait.Timeout(time.Second)):
			t.Fatal("SFTP server did not stop")
		}
	})
	result := receiveSSH(t, p.ready)
	require.NoError(t, result.err)
	t.Cleanup(func() { _ = result.backend.Close() })
	p.cancel() // A completed connection must outlive its setup context.
	return result.backend
}

type execReply struct {
	ExecResult
	err error
}

func peerCommand(ctx context.Context, b *SSHBackend, w io.Writer) <-chan execReply {
	done := make(chan execReply, 1)
	go func() {
		res, err := b.Execute(ctx, "fixture", ".", w)
		done <- execReply{res, err}
	}()
	return done
}

func TestSSHBackendStalledCommandIsolation(t *testing.T) {
	for _, stage := range []string{"open", "exec"} {
		t.Run(stage, func(t *testing.T) {
			p := newSSHPeer(t)
			b := p.backend(t)
			var out bytes.Buffer
			live := peerCommand(t.Context(), b, &out)
			sibling, requests, err := receiveSSH(t, p.channels).Accept()
			require.NoError(t, err)
			defer sibling.Close()
			start := receiveSSH(t, requests)
			require.Equal(t, "exec", start.Type)
			require.NoError(t, start.Reply(true, nil))

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var discarded bytes.Buffer
			held := peerCommand(ctx, b, &discarded)
			pending := receiveSSH(t, p.channels)
			var ch ssh.Channel
			var reqs <-chan *ssh.Request
			var exec *ssh.Request
			if stage == "exec" {
				ch, reqs, err = pending.Accept()
				require.NoError(t, err)
				exec = receiveSSH(t, reqs)
				require.Equal(t, "exec", exec.Type)
			}
			cancel()
			result := receiveSSH(t, held)
			require.NoError(t, result.err)
			require.Equal(t, -1, result.ExitCode)
			if stage == "exec" {
				require.NotNil(t, result.Teardown)
				require.False(t, result.Teardown.Confirmed)
			} else {
				require.Nil(t, result.Teardown)
			}

			// The sibling and file subsystem must work before the late reply.
			_, err = io.WriteString(sibling, "still here")
			require.NoError(t, err)
			_, err = sibling.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			require.NoError(t, err)
			require.NoError(t, sibling.Close())
			finished := receiveSSH(t, live)
			require.NoError(t, finished.err)
			require.Equal(t, 0, finished.ExitCode)
			require.Equal(t, "still here", out.String())
			require.NoError(t, b.WriteFile(t.Context(), "probe", []byte("ok")))
			if exec == nil {
				ch, reqs, err = pending.Accept()
				require.NoError(t, err)
			} else {
				// A late reply or write can already see a closed channel.
				_ = exec.Reply(true, nil)
				_, _ = io.WriteString(ch, "late")
			}
			defer ch.Close()
			for {
				select {
				case req, ok := <-reqs:
					if !ok {
						require.Empty(t, discarded.String())
						return
					}
					require.NotEqual(t, "exec", req.Type, "unexpected or repeated exec")
				case <-time.After(testwait.Timeout(time.Second)):
					t.Fatal("abandoned session was not closed")
				}
			}
		})
	}
}

func TestSSHBackendCancelRunningCommand(t *testing.T) {
	p := newSSHPeer(t)
	b := p.backend(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	done := peerCommand(ctx, b, writer)
	ch, reqs, err := receiveSSH(t, p.channels).Accept()
	require.NoError(t, err)
	defer ch.Close()
	exec := receiveSSH(t, reqs)
	require.Equal(t, "exec", exec.Type)
	require.NoError(t, exec.Reply(true, nil))
	// A peer without the supervisor never acknowledges the challenge.
	_, err = ch.Write([]byte("x"))
	require.NoError(t, err)
	_, err = io.ReadFull(reader, make([]byte, 1))
	require.NoError(t, err)
	cancel()
	signal := receiveSSH(t, reqs)
	require.Equal(t, "signal", signal.Type)
	var payload struct{ Name string }
	require.NoError(t, ssh.Unmarshal(signal.Payload, &payload))
	require.Equal(t, string(ssh.SIGTERM), payload.Name)
	_ = ch.Close()
	result := receiveSSH(t, done)
	require.NoError(t, result.err)
	require.Equal(t, -1, result.ExitCode)
	require.NotNil(t, result.Teardown)
	require.False(t, result.Teardown.Confirmed)
	require.NoError(t, b.WriteFile(t.Context(), "after", []byte("ok")))
}

func TestSSHGroupRequiresProof(t *testing.T) {
	for _, mode := range []string{"verified", "stdout", "invalid", "trailing", "bad-exit", "missing-exit"} {
		t.Run(mode, func(t *testing.T) {
			p := newSSHPeer(t)
			b := p.backend(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := peerCommand(ctx, b, cancelSSHOnOutput{cancel})
			ch, reqs, err := receiveSSH(t, p.channels).Accept()
			require.NoError(t, err)
			defer ch.Close()
			require.NoError(t, receiveSSH(t, reqs).Reply(true, nil))
			_, err = ch.Write([]byte("ready"))
			require.NoError(t, err)
			proof, err := io.ReadAll(ch)
			require.NoError(t, err)
			require.Len(t, proof, 33)
			dest := ch.Stderr()
			var status uint32
			switch mode {
			case "stdout":
				dest = ch
			case "invalid":
				proof[0] ^= 1
			case "trailing":
				proof = append(proof, '!')
			case "bad-exit":
				status = 1
			}
			_, err = dest.Write(proof[:4])
			require.NoError(t, err)
			_, err = dest.Write(proof[4:])
			require.NoError(t, err)
			if mode != "missing-exit" {
				_, err = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
				require.NoError(t, err)
			}
			require.NoError(t, ch.Close())
			result := receiveSSH(t, done)
			require.NoError(t, result.err)
			require.Equal(t, -1, result.ExitCode)
			require.NotNil(t, result.Teardown)
			require.Equal(t, mode == "verified", result.Teardown.Confirmed)
		})
	}
}

type cancelSSHOnOutput struct{ cancel context.CancelFunc }

func (w cancelSSHOnOutput) Write(data []byte) (int, error) {
	w.cancel()
	return len(data), nil
}

func TestSSHBackendCancelInitialSFTP(t *testing.T) {
	p := newSSHPeer(t)
	_ = receiveSSH(t, p.channels) // withhold the first session open
	p.cancel()
	result := receiveSSH(t, p.ready)
	require.ErrorIs(t, result.err, context.Canceled)
	require.Nil(t, result.backend)
}

func TestSSHBackendSetupBudget(t *testing.T) {
	p := newSSHPeer(t)
	b := p.backend(t)
	// Never acknowledge any of these opens. Each canceled caller must
	// leave just one pending setup until the server finally replies.
	var pending []ssh.NewChannel
	for range sshMaxPendingSetups {
		ctx, cancel := context.WithCancel(t.Context())
		done := peerCommand(ctx, b, io.Discard)
		pending = append(pending, receiveSSH(t, p.channels))
		cancel()
		result := receiveSSH(t, done)
		require.NoError(t, result.err)
		require.Equal(t, -1, result.ExitCode)
	}
	require.Len(t, b.setupSlots, sshMaxPendingSetups)
	// The caller itself has no deadline. The setup budget still bounds
	// the queue, and a timeout must not open another channel.
	_, err := b.execute(t.Context(), "queued", ".", io.Discard, 100*time.Millisecond)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	for _, ch := range pending {
		require.NoError(t, ch.Reject(ssh.ResourceShortage, "late rejection"))
	}
	testwait.For(t, time.Second, "all abandoned command setups drain", func() bool {
		return len(b.setupSlots) == 0
	})
	select {
	case <-p.channels:
		t.Fatal("queued command opened an extra channel")
	default:
	}
	require.NoError(t, b.WriteFile(t.Context(), "after", []byte("ok")))
}

func TestSSHBackendLateDirectoryReply(t *testing.T) {
	p := newSSHPeer(t)
	started, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	pause := &pausedSFTP{
		FileLister: p.files.FileList, dirClosed: make(chan struct{}, 1),
		pause: sync.OnceFunc(func() { close(started); <-resume }),
	}
	p.files.FileList = pause
	b := p.backend(t)
	defer release()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := b.ReadDir(ctx, ".")
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(testwait.Timeout(time.Second)):
		t.Fatal("OPENDIR did not reach SSH server")
	}
	cancel()
	require.ErrorIs(t, receiveSSH(t, done), context.Canceled)
	release()
	receiveSSH(t, pause.dirClosed)
	require.NoError(t, b.WriteFile(t.Context(), "after", []byte("ok")))
}

// Observe the real SFTP response boundary without changing the file store.
type controlledRename struct {
	sftp.PosixRenameFileCmder
	onRename            func(*sftp.Request) error
	attempts, fallbacks atomic.Int32
}

func (r *controlledRename) PosixRename(req *sftp.Request) error {
	r.attempts.Add(1)
	return r.onRename(req)
}

func (r *controlledRename) Filecmd(req *sftp.Request) error {
	if req.Method == "Rename" {
		r.fallbacks.Add(1)
	}
	return r.PosixRenameFileCmder.Filecmd(req)
}

func TestSSHBackendRenameReply(t *testing.T) {
	for _, mode := range []string{"cancel", "disconnect", "unsupported", "failed"} {
		t.Run(mode, func(t *testing.T) {
			p := newSSHPeer(t)
			handler := &controlledRename{PosixRenameFileCmder: p.files.FileCmd.(sftp.PosixRenameFileCmder)}
			p.files.FileCmd = handler
			committed, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			handler.onRename = func(req *sftp.Request) error {
				switch mode {
				case "unsupported":
					return sftp.ErrSSHFxOpUnsupported
				case "failed":
					return sftp.ErrSSHFxFailure
				}
				if err := handler.PosixRenameFileCmder.PosixRename(req); err != nil {
					return err
				}
				close(committed)
				if mode == "disconnect" {
					_ = p.Close()
				} else {
					<-resume
				}
				return nil
			}
			b := p.backend(t)
			defer release()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- b.WriteFile(ctx, "target", []byte("saved")) }()
			switch mode {
			case "cancel":
				select {
				case <-committed:
				case <-time.After(testwait.Timeout(time.Second)):
					t.Fatal("rename did not reach the peer")
				}
				cancel()
				err := receiveSSH(t, done)
				require.ErrorIs(t, err, context.Canceled)
				require.ErrorContains(t, err, "inspect the destination")
				release()
			case "disconnect":
				require.ErrorContains(t, receiveSSH(t, done), "inspect the destination")
				select {
				case <-committed:
				default:
					t.Fatal("connection lost before rename took effect")
				}
			case "unsupported":
				require.NoError(t, receiveSSH(t, done))
				require.EqualValues(t, 1, handler.fallbacks.Load())
			case "failed":
				require.Error(t, receiveSSH(t, done))
			}
			if mode != "disconnect" {
				entries, err := b.ReadDir(t.Context(), ".")
				require.NoError(t, err)
				if mode == "failed" {
					require.Empty(t, entries)
				} else {
					require.Len(t, entries, 1)
					require.Equal(t, "target", entries[0].Name)
					data, err := b.ReadFile(t.Context(), "target")
					require.NoError(t, err)
					require.Equal(t, "saved", string(data))
				}
			}
			require.EqualValues(t, 1, handler.attempts.Load())
			if mode != "unsupported" {
				require.Zero(t, handler.fallbacks.Load())
			}
		})
	}
}
