package computers

import (
	"io"
	"os/exec"
	"runtime"

	"github.com/packetcode/packetcode/internal/procrun"
	"github.com/packetcode/packetcode/internal/sandbox"
)

// StartShell starts a local shell in a managed group. Cancellation belongs
// to the session, independent of the foreground turn that requested it.
func (b *LocalBackend) StartShell(group *procrun.Group, command, cwd string, output io.Writer) (*ShellCommand, error) {
	dir, err := b.resolveExisting(cwd)
	if err != nil {
		return nil, err
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd", "/C", command)
	} else {
		cmd = exec.Command("sh", "-c", command)
	}
	cmd.Dir = dir
	if err := b.shellProfile.Wrap(cmd, b.realRoot); err != nil {
		return nil, err
	}
	defer sandbox.Release(cmd)
	applyShellCommandLine(cmd, command)
	return startShell(cmd, group, output)
}
