package procrun

import (
	"errors"
	"os/exec"
	"sync"
	"time"
)

// Group is a single containment boundary for one shell pipeline. A caller
// starts all roots before waiting, calls Wait on each, and closes the group
// even after a successful exit to collect remaining descendants. Close can
// also run concurrently with Wait to interrupt the whole pipeline.
type Group struct {
	mu      sync.Mutex
	leader  *exec.Cmd
	closed  bool
	outcome KillOutcome
	err     error
}

func (g *Group) Start(cmd *exec.Cmd) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return errors.New("process group is closed")
	}
	if cmd.Cancel != nil {
		return errors.New("use a plain command and cancel its whole process group")
	}
	prepareMember(cmd, g.leader)
	// A child left holding an inherited pipe must not prevent the caller
	// from reaching Close after the root has exited.
	cmd.WaitDelay = 250 * time.Millisecond
	if err := cmd.Start(); err != nil {
		return err
	}
	var err error
	if g.leader == nil {
		err = TrackTree(cmd)
		if err == nil {
			g.leader = cmd
		}
	} else {
		err = joinMember(cmd, g.leader)
	}
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	return err
}

func (g *Group) Close() (KillOutcome, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.closed {
		g.closed = true
		if g.leader == nil {
			g.outcome = KillOutcome{Method: KillMethodNone, Confirmed: true}
		} else {
			g.outcome, g.err = ReleaseTreeOutcome(g.leader)
		}
	}
	return g.outcome, g.err
}
