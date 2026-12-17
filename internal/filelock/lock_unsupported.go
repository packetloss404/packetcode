//go:build !windows && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package filelock

import "os"

func tryExclusive(*os.File) error { return os.ErrInvalid }
