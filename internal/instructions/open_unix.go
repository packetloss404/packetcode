//go:build unix

package instructions

import "syscall"

// A FIFO substituted between Lstat and OpenFile must not block the TUI.
const nonblock = syscall.O_NONBLOCK
