// Package sandbox confines explicitly requested local shell commands. It does
// not change the process running PacketCode, native tools, or remote shells.
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/packetcode/packetcode/internal/procrun"
)

type Profile string

const (
	Off            Profile = "off"
	ReadOnly       Profile = "read-only"
	WorkspaceWrite Profile = "workspace-write"
)

// Parse accepts an omitted profile as the original, unwrapped shell. Return
// the invalid value on error so accidentally ignoring the error cannot turn
// an explicit request into an unsandboxed command.
func Parse(raw string) (Profile, error) {
	if raw == "" {
		return Off, nil
	}
	switch p := Profile(strings.TrimSpace(raw)); p {
	case Off, ReadOnly, WorkspaceWrite:
		return p, nil
	default:
		return Profile(raw), errors.New("sandbox profile must be off, read-only or workspace-write")
	}
}

func (p Profile) Enabled() bool { return p != "" && p != Off }

// Check verifies local prerequisites. Use Probe to check actual kernel and
// filesystem support. Each launch repeats validation before starting a shell.
func (p Profile) Check() error {
	if !p.Enabled() {
		return nil
	}
	if p != ReadOnly && p != WorkspaceWrite {
		return errors.New("invalid sandbox profile")
	}
	return p.check()
}

// Wrap prepares a local sh -c command whose Dir has already been resolved.
// Keep the original exec.Cmd to preserve context cancellation. Callers must
// stop on error and defer Release(cmd) on success, then use normal procrun
// process tracking. No unconfined retry is permitted.
func (p Profile) Wrap(cmd *exec.Cmd, root string) error {
	if !p.Enabled() {
		return nil
	}
	if err := p.Check(); err != nil {
		return err
	}
	return p.wrap(cmd, root)
}

// Probe runs fixed shell checks through the actual launch path. No user
// command, shell configuration, or raw diagnostic text is involved.
func (p Profile) Probe(ctx context.Context, root string) error {
	if !p.Enabled() {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	verify := `test "$PWD" = /workspace && test "$HOME" = /tmp/home && test -d /proc/1 && test ! -e /etc`
	if p == ReadOnly {
		verify += " && test ! -w /workspace"
	}
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", verify)
	cmd.Dir = root
	if err := p.Wrap(cmd, root); err != nil {
		return err
	}
	defer Release(cmd)
	procrun.ConfigureTreeCancel(cmd)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("sandbox %s probe failed, check unprivileged namespaces and workspace mounts", p)
	}
	return nil
}
