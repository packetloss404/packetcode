package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/doctor"
	"github.com/packetcode/packetcode/internal/tools"
)

func TestSandboxRejectsMisspelledSetting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte("[sandbox]\nprofle = 'read-only'\n"), 0600))
	_, err := config.LoadFrom(path)
	require.ErrorContains(t, err, "unknown sandbox setting")
}

func TestSandboxConfigAndRuntime(t *testing.T) {
	defer isolateDoctorEnv(t)()
	cfg, opts := testRuntimeConfig(t)
	rt, err := buildPacketRuntime(t.Context(), opts)
	require.NoError(t, err)
	raw, ok := rt.Tools.Get("execute_command")
	require.True(t, ok)
	require.False(t, raw.(*tools.ExecuteCommandTool).SandboxProfile().Enabled())
	require.NoError(t, rt.Close())
	profiles := []string{"invalid", " "}
	if runtime.GOOS != "linux" {
		profiles = append(profiles, "read-only", "workspace-write")
	}
	for _, value := range profiles {
		cfg.Sandbox.Profile = value
		requireSaveConfig(t, cfg)
		opts.Config, err = config.Load()
		require.NoError(t, err)
		require.Equal(t, value, opts.Config.Sandbox.Profile)
		var report doctorReport
		doctor.AddSandboxCheck(&report, opts.Config, opts.Root)
		assertDoctorCheck(t, report, "permissions.sandbox", doctorFail)
		_, err = buildPacketRuntime(t.Context(), opts)
		require.ErrorContains(t, err, "sandbox")
	}
}
