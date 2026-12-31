package computers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/packetcode/packetcode/internal/diaglog"
	"github.com/packetcode/packetcode/internal/procrun"
)

const (
	sshDialTimeout      = 10 * time.Second
	sshKeepaliveEvery   = 30 * time.Second
	sshMaxPendingSetups = 8
	sshMaxReadFileBytes = maxReadFileBytes

	// SSHCancelDrainTimeout bounds command cancellation, including the
	// supervisor acknowledgement. Job owners allow this before force-close.
	SSHCancelDrainTimeout = 2 * time.Second
)

// SSHBackend maintains one authenticated SSH connection and one SFTP client.
// Command executions use independent SSH channels on the persistent
// connection, while file tools share the SFTP subsystem.
type SSHBackend struct {
	computer Computer
	root     string
	client   *ssh.Client
	sftp     *sftp.Client
	agent    io.ReadWriteCloser

	// A single slot serializes file tools without blocking independent
	// command channels, keepalives, or transport shutdown.
	sftpSlot chan struct{}
	// Unanswered channel opens cannot be recalled without disconnecting
	// the entire client. Bound outstanding setups, not running commands.
	setupSlots chan struct{}
	closeOnce  sync.Once
	closed     chan struct{}
}

// NewSSHBackend connects to a pinned SSH computer. Authentication uses the
// SSH_AUTH_SOCK and a configured identity path (or conventional ~/.ssh
// identities). Passwords and private-key contents are never persisted by
// PacketCode.
func NewSSHBackend(ctx context.Context, computer Computer) (*SSHBackend, error) {
	if computer.Kind != KindSSH {
		return nil, fmt.Errorf("ssh backend: computer %q is %s, not ssh", computer.Name, computer.Kind)
	}
	norm, err := computer.normalize(time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(norm.SSHUser) == "" {
		return nil, fmt.Errorf("ssh backend: computer %q has no SSH user", norm.Name)
	}
	if len(norm.ProjectRoots) == 0 || !path.IsAbs(norm.ProjectRoots[0]) {
		return nil, fmt.Errorf("ssh backend: project root must be an absolute POSIX path")
	}

	auth, agentConn, err := sshAuthMethods(norm.SSHIdentityFile)
	if err != nil {
		return nil, err
	}
	callback, err := pinnedHostKeyCallback(norm.SSHHostFingerprint)
	if err != nil {
		if agentConn != nil {
			_ = agentConn.Close()
		}
		return nil, err
	}
	config := &ssh.ClientConfig{
		User:            norm.SSHUser,
		Auth:            auth,
		HostKeyCallback: callback,
		Timeout:         sshDialTimeout,
	}
	addr := net.JoinHostPort(norm.SSHHost, fmt.Sprintf("%d", norm.SSHPort))
	dialer := net.Dialer{Timeout: sshDialTimeout, KeepAlive: sshKeepaliveEvery}
	raw, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		if agentConn != nil {
			_ = agentConn.Close()
		}
		diaglog.L().Warn("ssh.connect", "computer", norm.Name, "addr", addr, "user", norm.SSHUser, "stage", "dial", "error", err.Error())
		return nil, fmt.Errorf("ssh %s: dial: %w", norm.Name, err)
	}
	// Until the backend is handed off, this transport belongs only to the
	// constructor. Interrupt handshake, SFTP startup and root validation.
	setup, cancel := context.WithTimeout(ctx, sshDialTimeout)
	defer cancel()
	closeSetup := sync.OnceFunc(func() {
		_ = raw.Close()
		if agentConn != nil {
			_ = agentConn.Close()
		}
	})
	stop := context.AfterFunc(setup, closeSetup)
	setupError := func(stage string, err error) error {
		closeSetup()
		if setup.Err() != nil {
			err = setup.Err()
		}
		return fmt.Errorf("ssh %s: %s: %w", norm.Name, stage, err)
	}
	conn, chans, reqs, err := ssh.NewClientConn(raw, addr, config)
	if err != nil {
		diaglog.L().Warn("ssh.connect", "computer", norm.Name, "addr", addr, "user", norm.SSHUser, "stage", "handshake", "error", err.Error())
		return nil, setupError("handshake", err)
	}
	client := ssh.NewClient(conn, chans, reqs)
	sftpClient, err := sftp.NewClient(client)
	if err != nil {
		return nil, setupError("start sftp", err)
	}
	resolvedRoot, err := sftpClient.RealPath(path.Clean(norm.ProjectRoots[0]))
	if err != nil {
		return nil, setupError("resolve project root", err)
	}
	info, err := sftpClient.Stat(resolvedRoot)
	if err != nil {
		return nil, setupError("inspect project root", err)
	}
	if !info.IsDir() {
		return nil, setupError("inspect project root", fmt.Errorf("%s is not a directory", resolvedRoot))
	}
	if !stop() || setup.Err() != nil {
		return nil, setupError("connect", setup.Err())
	}
	b := &SSHBackend{
		computer:   norm,
		root:       path.Clean(resolvedRoot),
		client:     client,
		sftp:       sftpClient,
		sftpSlot:   make(chan struct{}, 1),
		setupSlots: make(chan struct{}, sshMaxPendingSetups),
		agent:      agentConn,
		closed:     make(chan struct{}),
	}
	diaglog.L().Info("ssh.connect", "computer", norm.Name, "addr", addr, "user", norm.SSHUser,
		"root", b.root, "agent", agentConn != nil)
	go b.keepalive()
	return b, nil
}

func (b *SSHBackend) ComputerID() string { return b.computer.ID }
func (b *SSHBackend) Kind() Kind         { return KindSSH }
func (b *SSHBackend) Root() string       { return b.root }

func (b *SSHBackend) Close() error {
	var first error
	b.closeOnce.Do(func() {
		close(b.closed)
		// Close the SSH transport first. This interrupts command and SFTP
		// channels without waiting for the SFTP slot, so Close remains a reliable
		// escape hatch when an operation is blocked in network I/O.
		if b.client != nil {
			first = b.client.Close()
		}
		if b.sftp != nil {
			// Closing SSH interrupts SFTP. Depending on which goroutine
			// observed shutdown, SFTP can report either EOF or a closed socket.
			err := b.sftp.Close()
			interrupted := b.client != nil && (errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed))
			if first == nil && !interrupted {
				first = err
			}
		}
		if b.agent != nil {
			if err := b.agent.Close(); first == nil {
				first = err
			}
		}
	})
	return first
}

func (b *SSHBackend) keepalive() {
	ticker := time.NewTicker(sshKeepaliveEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if b.client != nil {
				_, _, _ = b.client.SendRequest("keepalive@openssh.com", true, nil)
			}
		case <-b.closed:
			return
		}
	}
}

func pinnedHostKeyCallback(want string) (ssh.HostKeyCallback, error) {
	want = strings.TrimSpace(want)
	if !strings.HasPrefix(want, "SHA256:") {
		return nil, fmt.Errorf("ssh backend: a SHA256 host-key fingerprint is required; refusing unpinned host")
	}
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		got := ssh.FingerprintSHA256(key)
		if got != want {
			return fmt.Errorf("host key mismatch for %s (%s): got %s, want %s", hostname, remote, got, want)
		}
		return nil
	}, nil
}

func sshAuthMethods(identityFile string) ([]ssh.AuthMethod, io.ReadWriteCloser, error) {
	var methods []ssh.AuthMethod
	var agentConn io.ReadWriteCloser
	socket := strings.TrimSpace(os.Getenv("SSH_AUTH_SOCK"))
	if socket == "" && runtime.GOOS == "windows" {
		socket = `\\.\pipe\openssh-ssh-agent`
	}
	if socket != "" {
		if conn, err := dialSSHAgent(socket); err == nil {
			agentConn = conn
			methods = append(methods, ssh.PublicKeysCallback(agent.NewClient(conn).Signers))
		}
	}

	paths := []string{}
	if strings.TrimSpace(identityFile) != "" {
		paths = append(paths, identityFile)
	} else if home, err := os.UserHomeDir(); err == nil {
		for _, name := range []string{"id_ed25519", "id_ecdsa", "id_rsa"} {
			paths = append(paths, filepath.Join(home, ".ssh", name))
		}
	}
	var keyErrors []string
	for _, keyPath := range paths {
		expanded, err := expandIdentityPath(keyPath)
		if err != nil {
			keyErrors = append(keyErrors, err.Error())
			continue
		}
		data, err := os.ReadFile(expanded)
		if err != nil {
			if !os.IsNotExist(err) || strings.TrimSpace(identityFile) != "" {
				keyErrors = append(keyErrors, fmt.Sprintf("%s: %v", expanded, err))
			}
			continue
		}
		signer, err := ssh.ParsePrivateKey(data)
		if err != nil {
			var passphraseErr *ssh.PassphraseMissingError
			if errors.As(err, &passphraseErr) {
				keyErrors = append(keyErrors, fmt.Sprintf("%s is encrypted; load it into ssh-agent", expanded))
			} else {
				keyErrors = append(keyErrors, fmt.Sprintf("%s: %v", expanded, err))
			}
			continue
		}
		methods = append(methods, ssh.PublicKeys(signer))
		if strings.TrimSpace(identityFile) != "" {
			break
		}
	}
	if len(methods) == 0 {
		if agentConn != nil {
			_ = agentConn.Close()
		}
		detail := strings.Join(keyErrors, "; ")
		if detail != "" {
			detail = ": " + detail
		}
		return nil, nil, fmt.Errorf("ssh backend: no usable public-key authentication%s", detail)
	}
	return methods, agentConn, nil
}

func dialSSHAgent(socket string) (io.ReadWriteCloser, error) {
	if runtime.GOOS == "windows" && strings.HasPrefix(strings.ToLower(socket), `\\.\pipe\`) {
		return os.OpenFile(socket, os.O_RDWR, 0)
	}
	return net.Dial("unix", socket)
}

func expandIdentityPath(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("identity path is empty")
	}
	if name == "~" || strings.HasPrefix(name, "~/") || strings.HasPrefix(name, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if name == "~" {
			return home, nil
		}
		name = filepath.Join(home, name[2:])
	}
	abs, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}

// Most SFTP requests have no context parameter. Let a canceled caller
// leave immediately while its one outstanding request drains. The slot
// stays occupied until the worker has finished, so repeated cancellations
// cannot accumulate workers or race a pending write. Closing the transport
// to interrupt a single request would also disconnect unrelated SSH jobs.
func withSFTP[T any](ctx context.Context, b *SSHBackend, op func() (T, error)) (T, error) {
	var zero T
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-b.closed:
		return zero, net.ErrClosed
	case b.sftpSlot <- struct{}{}:
	}
	run := func() (T, error) {
		defer func() { <-b.sftpSlot }()
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		select {
		case <-b.closed:
			return zero, net.ErrClosed
		default:
			return op()
		}
	}
	if ctx.Done() == nil {
		return run()
	}
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		v, err := run()
		done <- result{v, err}
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

func (b *SSHBackend) Resolve(ctx context.Context, name string, forWrite bool) (string, error) {
	return withSFTP(ctx, b, func() (string, error) {
		return b.resolveLocked(ctx, name, forWrite)
	})
}

func (b *SSHBackend) resolveLocked(ctx context.Context, name string, forWrite bool) (string, error) {
	candidate, err := remoteCandidate(b.root, name)
	if err != nil {
		return "", err
	}
	if !forWrite {
		resolved, err := b.sftp.RealPath(candidate)
		if err != nil {
			return "", err
		}
		if !remotePathWithin(b.root, resolved) {
			return "", fmt.Errorf("path %q resolves outside project root", name)
		}
		return path.Clean(resolved), nil
	}
	if _, err := b.sftp.Lstat(candidate); err == nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		resolved, err := b.sftp.RealPath(candidate)
		if err != nil {
			return "", err
		}
		if !remotePathWithin(b.root, resolved) {
			return "", fmt.Errorf("path %q resolves outside project root", name)
		}
		return path.Clean(resolved), nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	ancestor := path.Dir(candidate)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if _, err := b.sftp.Lstat(ancestor); err == nil {
			resolved, err := b.sftp.RealPath(ancestor)
			if err != nil {
				return "", err
			}
			if !remotePathWithin(b.root, resolved) {
				return "", fmt.Errorf("path %q has an ancestor outside project root", name)
			}
			return candidate, nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := path.Dir(ancestor)
		if parent == ancestor {
			return "", fmt.Errorf("path %q has no existing ancestor", name)
		}
		ancestor = parent
	}
}

func remoteCandidate(root, name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		name = "."
	}
	if path.IsAbs(name) {
		return "", fmt.Errorf("absolute paths are not allowed: %s", name)
	}
	clean := path.Clean(strings.ReplaceAll(name, `\`, "/"))
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("path outside project root: %s", name)
	}
	candidate := path.Clean(path.Join(root, clean))
	if !remotePathWithin(root, candidate) {
		return "", fmt.Errorf("path outside project root: %s", name)
	}
	return candidate, nil
}

func remotePathWithin(root, target string) bool {
	root = path.Clean(root)
	target = path.Clean(target)
	return target == root || strings.HasPrefix(target, strings.TrimSuffix(root, "/")+"/")
}

func (b *SSHBackend) ReadFile(ctx context.Context, name string) ([]byte, error) {
	return withSFTP(ctx, b, func() ([]byte, error) {
		return b.readFileLocked(ctx, name)
	})
}

func (b *SSHBackend) readFileLocked(ctx context.Context, name string) ([]byte, error) {
	resolved, err := b.resolveLocked(ctx, name, false)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := b.sftp.Stat(resolved)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("remote read requires a regular file")
	}
	if info.Size() > sshMaxReadFileBytes {
		return nil, fmt.Errorf("remote file exceeds %d-byte read limit", sshMaxReadFileBytes)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := b.sftp.Open(resolved)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(sftpReader{ctx, f}, sshMaxReadFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > sshMaxReadFileBytes {
		return nil, fmt.Errorf("remote file exceeds %d-byte read limit", sshMaxReadFileBytes)
	}
	return data, nil
}

// Check for cancellation between chunks of a read or temporary upload.
type sftpReader struct {
	ctx context.Context
	r   io.Reader
}

func (r sftpReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func (b *SSHBackend) WriteFile(ctx context.Context, name string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// The caller can reuse its slice as soon as cancellation returns.
	if ctx.Done() != nil {
		data = bytes.Clone(data)
	}
	var committing atomic.Bool
	_, err := withSFTP(ctx, b, func() (struct{}, error) {
		return struct{}{}, b.writeFileLocked(ctx, name, data, &committing)
	})
	if err != nil && committing.Load() {
		return fmt.Errorf("remote rename unconfirmed, inspect the destination before retrying: %w", err)
	}
	return err
}

func (b *SSHBackend) writeFileLocked(ctx context.Context, name string, data []byte, committing *atomic.Bool) error {
	resolved, err := b.resolveLocked(ctx, name, true)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := b.sftp.MkdirAll(path.Dir(resolved)); err != nil {
		return fmt.Errorf("create remote parent dir: %w", err)
	}
	// Re-confine after directory creation to catch a symlink introduced in an
	// ancestor before opening the temporary file.
	resolved, err = b.resolveLocked(ctx, name, true)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if info, statErr := b.sftp.Stat(resolved); statErr == nil {
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(statErr) {
		return fmt.Errorf("inspect remote destination: %w", statErr)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	tmp := path.Join(path.Dir(resolved), fmt.Sprintf(".packetcode-write-%d.tmp", time.Now().UnixNano()))
	f, err := b.sftp.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return fmt.Errorf("create remote temp: %w", err)
	}
	cleanup := func() {
		_ = f.Close()
		_ = b.sftp.Remove(tmp)
	}
	if err := ctx.Err(); err != nil {
		cleanup()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		cleanup()
		return fmt.Errorf("chmod remote temp: %w", err)
	}
	if _, err := io.Copy(f, sftpReader{ctx, bytes.NewReader(data)}); err != nil {
		cleanup()
		return fmt.Errorf("write remote temp: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = b.sftp.Remove(tmp)
		return fmt.Errorf("close remote temp: %w", err)
	}
	// Never issue a new rename after observing cancellation. A rename
	// already sent to the peer cannot be recalled.
	committing.Store(true)
	if err := ctx.Err(); err != nil {
		_ = b.sftp.Remove(tmp)
		return err
	}
	err = b.sftp.PosixRename(tmp, resolved)
	// Only an explicit unsupported reply proves we can safely try the
	// standard operation. A lost reply can mean the rename already ran.
	var status *sftp.StatusError
	if errors.As(err, &status) && status.FxCode() == sftp.ErrSSHFxOpUnsupported {
		if err = ctx.Err(); err == nil {
			err = b.sftp.Rename(tmp, resolved)
		}
	}
	if err != nil {
		_ = b.sftp.Remove(tmp)
		return fmt.Errorf("rename remote temp: %w", err)
	}
	return nil
}

func (b *SSHBackend) ReadDir(ctx context.Context, name string) ([]FileEntry, error) {
	return withSFTP(ctx, b, func() ([]FileEntry, error) {
		return b.readDirLocked(ctx, name)
	})
}

func (b *SSHBackend) readDirLocked(ctx context.Context, name string) ([]FileEntry, error) {
	resolved, err := b.resolveLocked(ctx, name, false)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := b.sftp.Stat(resolved)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", name)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// ReadDirContext can discard a late OPENDIR reply before acquiring
	// the handle to close it. Let withSFTP cancel the caller and keep
	// draining this request until the handle has been closed.
	entries, err := b.sftp.ReadDir(resolved)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]FileEntry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, FileEntry{Name: entry.Name(), Size: entry.Size(), Mode: entry.Mode(), IsDir: entry.IsDir()})
	}
	return out, nil
}

func (b *SSHBackend) cwdLocked(ctx context.Context, cwd string) (string, error) {
	resolved := b.root
	var err error
	if strings.TrimSpace(cwd) != "" && cwd != "." {
		resolved, err = b.resolveLocked(ctx, cwd, false)
		if err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	info, err := b.sftp.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("remote cwd %s is not a directory", cwd)
	}
	return resolved, nil
}

func (b *SSHBackend) Execute(ctx context.Context, command, cwd string, output io.Writer) (ExecResult, error) {
	return b.execute(ctx, command, cwd, output, sshDialTimeout)
}

func (b *SSHBackend) execute(ctx context.Context, command, cwd string, output io.Writer, setupTimeout time.Duration) (ExecResult, error) {
	setup, cancel := context.WithTimeout(ctx, setupTimeout)
	defer cancel()
	// Release the SFTP slot before opening an independent command channel.
	resolved, err := withSFTP(setup, b, func() (string, error) {
		return b.cwdLocked(setup, cwd)
	})
	if err := ctx.Err(); err != nil {
		return ExecResult{ExitCode: -1}, nil
	}
	if err != nil {
		return ExecResult{}, err
	}

	locked := &lockedWriter{dst: output}
	defer locked.detach()
	remoteCommand := supervisedSSHCommand("cd -- " + shellQuote(resolved) + " || exit 1\n" + command)
	session, err := b.startCommand(setup, remoteCommand, locked)
	if err != nil {
		result := ExecResult{ExitCode: -1}
		if session != nil {
			// The exec request may already be running without a reply.
			result.Teardown = stopSSHCommand(session, nil)
		}
		if ctx.Err() != nil {
			return result, nil
		}
		return result, err
	}
	cancel() // Only the caller's deadline applies once exec is acknowledged.
	done := make(chan error, 1)
	go func() { done <- session.Wait() }()
	select {
	case runErr := <-done:
		_ = session.Close()
		if runErr == nil {
			return ExecResult{ExitCode: 0}, nil
		}
		if exitErr, ok := runErr.(*ssh.ExitError); ok {
			return ExecResult{ExitCode: exitErr.ExitStatus()}, nil
		}
		return ExecResult{}, runErr
	case <-ctx.Done():
		outcome := stopSSHCommand(session, done)
		return ExecResult{ExitCode: -1, Teardown: outcome}, nil
	}
}

// NewSession and Start both wait for the peer without accepting a context.
// Hand off the channel before issuing exec. If cancellation wins before
// handoff, the worker owns any late channel and must only close it.
func (b *SSHBackend) startCommand(ctx context.Context, command string, out io.Writer) (*sshCommand, error) {
	select {
	case b.setupSlots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-b.closed:
		return nil, net.ErrClosed
	}
	opened := make(chan *sshCommand)
	started := make(chan error, 1)
	go func() {
		defer func() { <-b.setupSlots }()
		if ctx.Err() != nil {
			return
		}
		session, err := b.client.NewSession()
		if err != nil {
			started <- fmt.Errorf("open ssh session: %w", err)
			return
		}
		if ctx.Err() != nil {
			_ = session.Close()
			return
		}
		control, err := session.StdinPipe()
		if err != nil {
			_ = session.Close()
			started <- fmt.Errorf("open SSH control pipe: %w", err)
			return
		}
		cmd := &sshCommand{Session: session, control: control}
		cmd.proof.output = out
		session.Stdout, session.Stderr = out, &cmd.proof
		select {
		case opened <- cmd:
		case <-ctx.Done():
			_ = session.Close()
			return
		}
		if ctx.Err() != nil {
			return
		}
		err = session.Start(command)
		started <- err
		if err != nil {
			_ = session.Close()
		}
	}()

	var session *sshCommand
	select {
	case session = <-opened:
	case err := <-started:
		return nil, err
	case <-ctx.Done():
		return nil, fmt.Errorf("open ssh session: %w", ctx.Err())
	}
	select {
	case err := <-started:
		if err != nil {
			return nil, fmt.Errorf("start remote command: %w", err)
		}
		return session, nil
	case <-ctx.Done():
		return session, fmt.Errorf("remote command may have started, check before retrying: %w", ctx.Err())
	}
}

// Share one drain budget between transport writes and an active Wait.
// When exec is still pending there is no Wait to drain.
func stopSSHCommand(session *sshCommand, done <-chan error) *procrun.KillOutcome {
	deadline := time.Now().Add(SSHCancelDrainTimeout)
	if done != nil {
		if outcome := session.cancelGroup(done, deadline.Add(-500*time.Millisecond)); outcome != nil {
			return outcome
		}
	}
	stopped := make(chan error, 1)
	go func() {
		err := session.Signal(ssh.SIGTERM)
		_ = session.Close()
		stopped <- err
	}()
	select {
	case err := <-stopped:
		if done != nil {
			drainSSHSession(done, time.Until(deadline))
		}
		return sshTeardownOutcome(err)
	case <-time.After(time.Until(deadline)):
		return &procrun.KillOutcome{Method: procrun.KillMethodNone, Reason: "SSH signal or channel close timed out, remote command may still be running"}
	}
}

// A channel signal alone never establishes group termination.
func sshTeardownOutcome(signalErr error) *procrun.KillOutcome {
	reason := "SIGTERM was sent to the remote session, but sshd may ignore channel signals and detached descendants may still be running"
	if signalErr != nil {
		reason = "the remote session could not be signalled (" + signalErr.Error() + "), remote processes may still be running"
	}
	return &procrun.KillOutcome{Method: procrun.KillMethodNone, Reason: reason}
}

// Give Wait a bounded opportunity to finish. Backend.Close can interrupt
// any remaining I/O when the shared transport is no longer needed.
func drainSSHSession(done <-chan error, timeout time.Duration) {
	if timeout <= 0 {
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

type lockedWriter struct {
	mu  sync.Mutex
	dst io.Writer
}

// A late exec reply or an undrained session must never write into the
// caller's buffer after Execute returns.
func (w *lockedWriter) detach() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.dst = io.Discard
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dst.Write(p)
}
