//go:build !linux

package sandbox

import (
	"fmt"
	"os/exec"
	"runtime"
)

func (p Profile) check() error {
	return fmt.Errorf("shell sandbox %s is unavailable on %s, requires Linux with bubblewrap", p, runtime.GOOS)
}

func (p Profile) wrap(*exec.Cmd, string) error { return p.check() }

func Release(*exec.Cmd) {}
