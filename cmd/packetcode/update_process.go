//go:build !linux && !darwin

package main

import (
	"os"
	"os/exec"
)

// Keep the terminal attached until the replacement exits on Windows.
func runReplacement(path string, args []string) error {
	cmd := exec.Command(path, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
