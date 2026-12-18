//go:build !linux && !darwin

package update

import "os/exec"

func (*Client) AdminCommand() *exec.Cmd { return nil }
