//go:build !windows && !linux

package main

import "github.com/packetcode/packetcode/internal/config"

func launchHalfScreenTerminal(_ *config.Config, _ []string) bool { return false }

func placeTerminalWindow(_ string) bool { return false }

func serveTerminalBridge() bool { return false }
