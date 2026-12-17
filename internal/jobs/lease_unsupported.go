//go:build !windows && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package jobs

import "os"

func lockJobFile(*os.File) error { return os.ErrInvalid }
