//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package jobs

import (
	"os"

	"golang.org/x/sys/unix"
)

func lockJobFile(f *os.File) error {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if err == unix.EWOULDBLOCK {
		return errLeaseBusy
	}
	return err
}
