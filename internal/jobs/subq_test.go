package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider/subq"
)

func TestSubQJobUsesSavantInsteadOfUnrelatedActiveModel(t *testing.T) {
	mgr, _ := newTestManager(t, &scriptedProvider{})
	mgr.cfg.Registry.Register(subq.New(""))
	binding, problem := mgr.resolveProviderModel(SpawnRequest{Provider: "subq"})
	require.Nil(t, problem)
	assert.Equal(t, subq.DefaultModel, binding.model)
	_, problem = mgr.resolveProviderModel(SpawnRequest{Provider: "subq", Model: "subq-snap-1.3"})
	require.NotNil(t, problem)
	assert.Equal(t, "unknown_model", problem.Code)
}
