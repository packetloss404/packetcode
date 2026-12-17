package main

import (
	"flag"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTerminalChildArgs(t *testing.T) {
	const token = "0123456789abcdef"
	args := []string{"--provider", "subq", "--model", "my model", "--continue"}
	child, id := terminalChildArgs(append([]string{terminalChildPrefix + token}, args...))
	require.Equal(t, token, id)
	require.Equal(t, args, child)
	for _, original := range [][]string{
		nil, {"--in-place"}, {terminalChildPrefix + "short"}, {terminalChildPrefix + "0123456789abcdeg"},
		{"run", terminalChildPrefix + token},
	} {
		parsed, id := terminalChildArgs(original)
		require.Empty(t, id)
		require.Equal(t, original, parsed)
	}
	fs := flag.NewFlagSet("packetcode", flag.ContinueOnError)
	flags := registerFlags(fs)
	require.False(t, *flags.inPlace)
	require.NoError(t, fs.Parse([]string{"--in-place"}))
	require.True(t, *flags.inPlace)
}

func TestTerminalBridgeRequest(t *testing.T) {
	launch := terminalBridgeRequest{
		Distro: "Ubuntu-26.04", User: "test", Directory: "/work/two words", Program: "/usr/bin/packetcode",
		Args: []string{"--model", "foo bar"},
	}
	require.True(t, launch.valid())
	const token = "0123456789abcdef"
	require.True(t, terminalBridgeRequest{Token: token}.valid())
	require.False(t, terminalBridgeRequest{}.valid())
	for _, change := range []func(*terminalBridgeRequest){
		func(r *terminalBridgeRequest) { r.Token = "bad" },
		func(r *terminalBridgeRequest) { r.Token = token },
		func(r *terminalBridgeRequest) { r.Directory = "relative" },
		func(r *terminalBridgeRequest) { r.Program = "packetcode" },
		func(r *terminalBridgeRequest) { r.User = "" },
		func(r *terminalBridgeRequest) { r.Distro = "--help" },
		func(r *terminalBridgeRequest) { r.Directory = "/tmp/\xff" },
		func(r *terminalBridgeRequest) { r.Args = []string{"--model", "foo;new-tab"} },
		func(r *terminalBridgeRequest) { r.Args = []string{"--model", "foo\x00bar"} },
	} {
		bad := launch
		change(&bad)
		require.False(t, bad.valid(), "%+v", bad)
	}
}
