//go:build !windows && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package filelock

import (
	"errors"
	"os"
)

func tryExclusive(*os.File) error { return errors.ErrUnsupported }

func unlock(*os.File) error { return nil }
