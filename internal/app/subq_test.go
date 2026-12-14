package app

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider/subq"
)

func TestSubQProviderModelAndEffortSwitches(t *testing.T) {
	r := newTestApp(t)
	t.Setenv("HOME", r.tmp)
	t.Setenv("USERPROFILE", r.tmp)
	p := subq.New("")
	r.reg.Register(p)
	require.NoError(t, r.app.applyProviderSwitch("subq"))
	_, id := r.reg.Active()
	assert.Equal(t, subq.DefaultModel, id)
	r.app.handleSlashCommand("effort", nil, "/effort")
	convContains(t, r.app, "low, high, max")
	r.app.handleSlashCommand("effort", []string{"max"}, "/effort max")
	assert.Equal(t, "max", r.cfg.Providers["subq"].ReasoningEffort)
	r.app.handleSlashCommand("effort", []string{"medium"}, "/effort medium")
	assert.Equal(t, "max", p.ReasoningEffort(id))
	require.NoError(t, r.app.applyModelSwitch(subq.LatestModel))
	require.Error(t, r.app.applyModelSwitch("subq-snap-1.3"))
	assert.Equal(t, subq.LatestModel, r.cfg.Default.Model)
	r.app.handleSlashCommand("effort", []string{"default"}, "/effort default")
	assert.Equal(t, "high", p.ReasoningEffort(subq.LatestModel))
	assert.Empty(t, r.cfg.Providers["subq"].ReasoningEffort)
	require.NoError(t, r.app.applyProviderSwitch(r.prov.Slug()))
	assert.Equal(t, r.prov.Slug(), r.cfg.Default.Provider)
}
