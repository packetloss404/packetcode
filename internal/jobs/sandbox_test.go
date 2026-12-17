package jobs

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/sandbox"
	"github.com/packetcode/packetcode/internal/tools"
)

func TestJobShellInheritsSandboxAtWorktreeRoot(t *testing.T) {
	root := t.TempDir()
	worktree := t.TempDir()
	reg := makeMainRegistry(t, root)
	reg.Register(tools.NewExecuteCommandTool(root).WithSandbox(sandbox.ReadOnly))
	m := &Manager{cfg: Config{Tools: reg, Root: root}}
	job := m.buildJobToolRegistry(0, true, "id", nil, nil, worktree)
	raw, ok := job.Get("execute_command")
	require.True(t, ok)
	shell := raw.(*tools.ExecuteCommandTool)
	require.Equal(t, sandbox.ReadOnly, shell.SandboxProfile())
	require.Equal(t, worktree, shell.Root)
	require.Contains(t, shell.Description(), "read-only")
}
