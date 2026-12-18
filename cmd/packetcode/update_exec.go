//go:build linux || darwin

package main

import (
	"os"
	"syscall"
)

func runReplacement(path string, args []string) error {
	return syscall.Exec(path, append([]string{path}, args...), os.Environ())
}
