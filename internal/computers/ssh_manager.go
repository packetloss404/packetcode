package computers

import (
	"context"
	"fmt"
	"io"
	"net"
	"path"
	"reflect"
	"slices"
	"sync"
	"time"
)

// SSHManager lends exclusive transports to remote workers. Concurrent jobs
// never share a connection. Reuse is possible only between complete leases.
// Only preflight can replace a stale connection. Tool calls run exactly once.
type SSHManager struct {
	mu      sync.Mutex
	closed  bool
	current map[string]*generation
	active  map[*sshLease]bool
	dial    func(context.Context, Computer) (managedSSH, error)
}

type managedSSH interface {
	RuntimeBackend
	checkRoot(context.Context) error
}

// Identity is the generation pointer, even if A changes to B and back to A.
// Keep at most one warm transport per computer and only briefly.
type generation struct {
	registration Computer
	idle         managedSSH
	dir          string
	timer        *time.Timer
}

func NewSSHManager() *SSHManager {
	return &SSHManager{
		current: make(map[string]*generation),
		active:  make(map[*sshLease]bool),
		dial: func(ctx context.Context, c Computer) (managedSSH, error) {
			return NewSSHBackend(ctx, c)
		},
	}
}

func (g *generation) take() managedSSH {
	if g.timer != nil {
		g.timer.Stop()
		g.timer = nil
	}
	b := g.idle
	g.idle = nil
	return b
}

// Invalidate prevents any outstanding lease from returning to this cache.
func (m *SSHManager) Invalidate(id string) {
	m.mu.Lock()
	g := m.current[id]
	delete(m.current, id)
	var idle managedSSH
	if g != nil {
		idle = g.take()
	}
	m.mu.Unlock()
	if idle != nil {
		_ = idle.Close()
	}
}

// Open takes a freshly checked registry entry and a worker root. The latter
// may be a manager-created worktree and is matched independently.
func (m *SSHManager) Open(ctx context.Context, c Computer, dir string) (RuntimeBackend, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.ID == "" || c.Kind != KindSSH || !path.IsAbs(dir) {
		return nil, fmt.Errorf("SSH lease requires a registered computer and absolute root")
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, net.ErrClosed
	}
	g := m.current[c.ID]
	var b, evicted managedSSH
	if g == nil || !reflect.DeepEqual(g.registration, c) {
		if g != nil {
			evicted = g.take()
		}
		c.ProjectRoots = slices.Clone(c.ProjectRoots)
		g = &generation{registration: c}
		m.current[c.ID] = g
	} else if g.dir == dir {
		b = g.take()
	}
	m.mu.Unlock()
	if evicted != nil {
		_ = evicted.Close()
	}
	previousRoot := ""
	if b != nil {
		previousRoot = b.Root()
		probe, cancel := context.WithTimeout(ctx, sshDialTimeout)
		err := b.checkRoot(probe)
		cancel()
		if err != nil {
			_ = b.Close()
			b = nil
		}
	}
	if b == nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c.ProjectRoots = []string{dir}
		var err error
		b, err = m.dial(ctx, c)
		if err != nil {
			return nil, err
		}
		if previousRoot != "" && b.Root() != previousRoot {
			_ = b.Close()
			return nil, fmt.Errorf("SSH workspace root changed while reconnecting")
		}
	}
	m.mu.Lock()
	if m.closed || m.current[c.ID] != g || ctx.Err() != nil {
		m.mu.Unlock()
		_ = b.Close()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, net.ErrClosed
	}
	l := &sshLease{manager: m, generation: g, backend: b, dir: dir}
	m.active[l] = true
	m.mu.Unlock()
	return l, nil
}

// Recheck both canonicalization and directory existence without a command.
func (b *SSHBackend) checkRoot(ctx context.Context) error {
	_, err := withSFTP(ctx, b, func() (struct{}, error) {
		root, err := b.sftp.RealPath(path.Clean(b.computer.ProjectRoots[0]))
		if err != nil || path.Clean(root) != b.root {
			return struct{}{}, fmt.Errorf("SSH workspace root unavailable or changed")
		}
		st, err := b.sftp.Stat(root)
		if err != nil || !st.IsDir() {
			return struct{}{}, fmt.Errorf("SSH workspace directory unavailable")
		}
		return struct{}{}, nil
	})
	return err
}

func (m *SSHManager) Close() {
	m.mu.Lock()
	m.closed = true
	var closeList []managedSSH
	for _, g := range m.current {
		if b := g.take(); b != nil {
			closeList = append(closeList, b)
		}
	}
	clear(m.current)
	for l := range m.active {
		closeList = append(closeList, l.backend)
	}
	clear(m.active)
	m.mu.Unlock()
	for _, b := range closeList {
		_ = b.Close()
	}
}

type sshLease struct {
	manager    *SSHManager
	generation *generation
	backend    managedSSH
	dir        string
	// Guarded by manager.mu. Close interrupts unfinished calls and never
	// offers a connection with outstanding or failed operations for reuse.
	running int
	failed  bool
}

func (l *sshLease) ComputerID() string { return l.backend.ComputerID() }
func (l *sshLease) Root() string       { return l.backend.Root() }
func (l *sshLease) Kind() Kind         { return l.backend.Kind() }

func (l *sshLease) Close() error {
	m := l.manager
	m.mu.Lock()
	if !m.active[l] {
		m.mu.Unlock()
		return nil
	}
	delete(m.active, l)
	g := l.generation
	if l.failed || l.running != 0 || m.current[g.registration.ID] != g || g.idle != nil {
		m.mu.Unlock()
		return l.backend.Close()
	}
	g.idle, g.dir = l.backend, l.dir
	var timer *time.Timer
	timer = time.AfterFunc(time.Minute, func() {
		m.mu.Lock()
		var idle managedSSH
		if g.timer == timer {
			idle = g.take()
		}
		m.mu.Unlock()
		if idle != nil {
			_ = idle.Close()
		}
	})
	g.timer = timer
	m.mu.Unlock()
	return nil
}

func leaseCall[T any](ctx context.Context, l *sshLease, op func() (T, error)) (v T, err error) {
	m := l.manager
	m.mu.Lock()
	if !m.active[l] {
		m.mu.Unlock()
		return v, net.ErrClosed
	}
	l.running++
	m.mu.Unlock()
	success := false
	defer func() {
		m.mu.Lock()
		l.running--
		l.failed = l.failed || !success
		m.mu.Unlock()
	}()
	if err = ctx.Err(); err == nil {
		v, err = op()
	}
	success = err == nil && ctx.Err() == nil
	return v, err
}

func (l *sshLease) Resolve(ctx context.Context, name string, write bool) (string, error) {
	return leaseCall(ctx, l, func() (string, error) { return l.backend.Resolve(ctx, name, write) })
}

func (l *sshLease) ReadFile(ctx context.Context, name string) ([]byte, error) {
	return leaseCall(ctx, l, func() ([]byte, error) { return l.backend.ReadFile(ctx, name) })
}

func (l *sshLease) WriteFile(ctx context.Context, name string, data []byte) error {
	_, err := leaseCall(ctx, l, func() (struct{}, error) { return struct{}{}, l.backend.WriteFile(ctx, name, data) })
	return err
}

func (l *sshLease) ReadDir(ctx context.Context, name string) ([]FileEntry, error) {
	return leaseCall(ctx, l, func() ([]FileEntry, error) { return l.backend.ReadDir(ctx, name) })
}

func (l *sshLease) Execute(ctx context.Context, command, cwd string, output io.Writer) (ExecResult, error) {
	return leaseCall(ctx, l, func() (ExecResult, error) { return l.backend.Execute(ctx, command, cwd, output) })
}
