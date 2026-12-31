package app

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/computers"
	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/workflow"
)

type appRemoteWorkflowFixture struct {
	root  string
	reads int
}

func (f *appRemoteWorkflowFixture) Root() string       { return f.root }
func (f *appRemoteWorkflowFixture) ComputerID() string { return "pc_fixture" }
func (f *appRemoteWorkflowFixture) ReadDir(context.Context, string) ([]computers.FileEntry, error) {
	f.reads++
	return []computers.FileEntry{{Name: "proof.toml"}}, nil
}
func (f *appRemoteWorkflowFixture) ReadFile(context.Context, string) ([]byte, error) {
	return []byte(pipelineTOML), nil
}

func TestWorkflowDiscoveryRunsOffUIThreadAndDiscardsStaleRefresh(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	mgr := wireJobsManagerForSlashTest(t, r)
	t.Cleanup(func() { require.NoError(t, mgr.Shutdown(testwait.Timeout(time.Second))) })
	a.workflow = workflow.NewEngine(mgr)
	src := &appRemoteWorkflowFixture{root: a.deps.WorkingDir}
	a.deps.RemoteWorkflows = src
	a.deps.RemoteWorkspace = true
	a.deps.ComputerID = src.ComputerID()
	_, first := a.handleWorkflowCommand([]string{"discover"})
	_, second := a.handleWorkflowCommand([]string{"discover"})
	require.Zero(t, src.reads)
	a.updateInner(first())
	require.NotContains(t, a.workflowLoader.List(), "remote/proof")
	a.updateInner(second())
	require.Contains(t, a.workflowLoader.List(), "remote/proof")
	a.handleWorkflowCommand([]string{"validate", "remote/proof"})
	convContains(t, a, "remote/proof is valid")
	a.handleWorkflowCommand([]string{"run", "--computer", "different", "remote/proof"})
	convContains(t, a, "originating SSH workspace")
	require.Empty(t, mgr.List())
}
