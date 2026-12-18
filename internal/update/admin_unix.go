//go:build linux || darwin

package update

import (
	"os"
	"os/exec"
	"syscall"
)

// AdminCommand is offered only after an ordinary update lacked permission.
// Never run a user-owned executable, a PATH lookup, or a shell as root.
func (c *Client) AdminCommand() *exec.Cmd {
	const exe = "/usr/local/bin/packetcode"
	const sudo = "/usr/bin/sudo"
	if c.target != exe || c.original == nil || os.Geteuid() == 0 {
		return nil
	}
	for _, name := range []string{"/usr", "/usr/local", "/usr/local/bin", exe, "/usr/bin", sudo} {
		info, err := os.Lstat(name)
		if err != nil || info.Mode()&022 != 0 || info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != 0 {
			return nil
		}
		if name == exe && !os.SameFile(info, c.original) {
			return nil
		}
	}
	cmd := exec.Command(sudo, "-H", "--", exe, "update")
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "TERM=" + os.Getenv("TERM")}
	return cmd
}
