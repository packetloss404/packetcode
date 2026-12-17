package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/packetcode/packetcode/internal/config"
)

func inWSLTerminal() bool {
	return os.Getenv("WSL_DISTRO_NAME") != "" && term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
}

func launchHalfScreenTerminal(cfg *config.Config, args []string) bool {
	if !cfg.Behavior.WSLHalfScreen || !inWSLTerminal() || hasWSLOverrides(cfg, os.Environ()) {
		return false
	}
	exe, exeErr := os.Executable()
	cwd, cwdErr := os.Getwd()
	current, err := user.Current()
	if exeErr != nil || cwdErr != nil || err != nil || os.Getenv("HOME") != current.HomeDir {
		return false
	}
	return runTerminalBridge(terminalBridgeRequest{
		Distro: os.Getenv("WSL_DISTRO_NAME"), User: current.Username, Directory: cwd, Program: exe, Args: args,
	})
}

// A new wsl.exe session starts outside the invoking shell. Stay here when
// it supplies overrides, so keys never need to cross the bridge.
func hasWSLOverrides(cfg *config.Config, env []string) bool {
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		if value == "" {
			continue
		}
		if strings.HasPrefix(key, "PACKETCODE_") {
			return true
		}
		for _, pc := range cfg.Providers {
			if key == strings.TrimSpace(pc.APIKeyEnv) {
				return true
			}
		}
	}
	return false
}

func placeTerminalWindow(token string) bool {
	if !inWSLTerminal() || !runTerminalBridge(terminalBridgeRequest{Token: token}) {
		return false
	}
	fmt.Fprint(os.Stdout, "\x1b]0;PacketCode (WSL2)\a")
	return true
}

func runTerminalBridge(request terminalBridgeRequest) bool {
	if !request.valid() {
		return false
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "packetcode.exe", terminalBridgeFlag)
	cmd.Stdin = bytes.NewReader(payload)
	return cmd.Run() == nil
}

func serveTerminalBridge() bool { return false }
