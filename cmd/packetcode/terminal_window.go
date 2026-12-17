package main

import (
	"encoding/hex"
	"path"
	"strings"
	"unicode/utf8"
)

const terminalChildPrefix = "--packetcode-terminal-child="
const terminalBridgeFlag = "--packetcode-wsl-window"

type terminalOptions struct {
	args       []string
	childToken string
	inPlace    bool
}

type terminalBridgeRequest struct {
	Distro    string
	User      string
	Directory string
	Program   string
	Args      []string
	Token     string
}

// Windows Terminal treats semicolons as action separators even inside quoted
// arguments. JSON also replaces invalid UTF-8 in Linux paths and arguments.
func safeTerminalArgs(args ...string) bool {
	for _, arg := range args {
		if !utf8.ValidString(arg) || strings.ContainsAny(arg, ";\x00\r\n") {
			return false
		}
	}
	return true
}

func (r terminalBridgeRequest) valid() bool {
	if r.Token != "" {
		return validTerminalToken(r.Token) && r.Distro == "" && r.User == "" &&
			r.Directory == "" && r.Program == "" && len(r.Args) == 0
	}
	return r.Distro != "" && !strings.HasPrefix(r.Distro, "-") &&
		r.User != "" && !strings.HasPrefix(r.User, "-") &&
		path.IsAbs(r.Directory) && path.IsAbs(r.Program) &&
		safeTerminalArgs(r.Distro, r.User, r.Directory, r.Program) && safeTerminalArgs(r.Args...)
}

func validTerminalToken(token string) bool {
	if len(token) != 16 {
		return false
	}
	_, err := hex.DecodeString(token)
	return err == nil
}

func terminalChildArgs(args []string) ([]string, string) {
	if len(args) > 0 {
		if token, found := strings.CutPrefix(args[0], terminalChildPrefix); found && validTerminalToken(token) {
			return args[1:], token
		}
	}
	return args, ""
}
