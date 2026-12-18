package main

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/update"
)

type fakeReleaseClient struct {
	*update.Client
	calls int
	err   error
}

func (c *fakeReleaseClient) Check(context.Context, bool) (update.Release, error) {
	return update.Release{Tag: "v0.10.0", Notes: "release details"}, nil
}
func (c *fakeReleaseClient) Install(context.Context, update.Release) error { c.calls++; return c.err }

func TestUpdateCLI(t *testing.T) {
	var out, errs bytes.Buffer
	for _, bad := range [][]string{{"force"}, {"check", "extra"}, {"sudo"}, {"v0.1.0"}} {
		require.Equal(t, 2, runUpdateCommand(bad, &out, &errs))
	}
	for _, tc := range []struct {
		action, version, want string
		calls                 int
	}{
		{"check", "0.9.1", "available", 0},
		{"notes", "0.9.1", "release details", 0},
		{"", "0.9.1", "Installed PacketCode v0.10.0", 1},
		{"", "0.10.0", "up to date", 0},
		{"", "0.11.0", "up to date", 0},
		{"", "dev", "cannot self-update", 0},
	} {
		out.Reset()
		c := &fakeReleaseClient{Client: update.New(tc.version, t.TempDir())}
		var args []string
		if tc.action != "" {
			args = []string{tc.action}
		}
		require.Zero(t, updateCommand(c, args, &out, &errs))
		require.Contains(t, out.String(), tc.want)
		require.Equal(t, tc.calls, c.calls)
	}
	c := &fakeReleaseClient{Client: update.New("0.9.1", t.TempDir()), err: errors.New("invalid signature")}
	require.Equal(t, 1, updateCommand(c, nil, &out, &errs))
	require.Contains(t, errs.String(), "invalid signature")
}
