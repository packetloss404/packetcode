package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/cost"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

func TestLocalBudgetWarningsAndLimits(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	t.Setenv(config.HomeEnv, r.tmp)
	path, err := config.ConfigPath()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte("# preserved\n[behavior]\nauto_compact_threshold = 75\n"), 0600))
	tr, err := cost.NewTracker(filepath.Join(r.tmp, "paid.json"), func(_, _ string) (float64, float64) { return 10, 10 })
	require.NoError(t, err)
	a.deps.CostTracker = tr
	submit := func(line string) { a.updateInner(input.SubmitMsg{Text: line}) }
	submit("/limits")
	convContains(t, a, "Requests · unreported")
	submit("/stats")
	convContains(t, a, "No dated usage")
	submit("/stats 91")
	convContains(t, a, "usage: /stats")
	for _, bad := range []string{"NaN", "+Inf", "0", "-42", "10 101", "10 0", "off 50"} {
		submit("/limits budget " + bad)
		require.Zero(t, r.cfg.Behavior.MonthlyBudgetUSD)
	}
	submit("/limits budget 10 75")
	require.Equal(t, 10.0, r.cfg.Behavior.MonthlyBudgetUSD, convText(a))
	saved, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(saved), "# preserved")
	require.NotContains(t, string(saved), "sk-test")
	cfg, err := config.Load()
	require.NoError(t, err)
	require.Equal(t, 75, cfg.Behavior.BudgetWarningPercent)
	require.Equal(t, 75, cfg.Behavior.AutoCompactThreshold)
	require.Equal(t, 10.0, cfg.Behavior.MonthlyBudgetUSD)
	require.NoError(t, tr.RecordReceipt("one", "fake", "fake-model", 749999, 0, 0, 0))
	a.checkBudgetWarning()
	require.Zero(t, a.warnedLevel)
	require.NoError(t, tr.RecordReceipt("two", "fake", "fake-mini", 1, 0, 0, 0))
	a.checkBudgetWarning()
	a.checkBudgetWarning()
	require.Equal(t, 75, a.warnedLevel)
	require.Equal(t, 1, strings.Count(convText(a), "Monthly budget warning"))
	require.NoError(t, tr.RecordReceipt("two", "fake", "fake-mini", 0, 250000, 0, 0))
	a.checkBudgetWarning()
	require.Equal(t, 100, a.warnedLevel)
	submit("/stats 1")
	convContains(t, a, "fake/fake-mini")
	convContains(t, a, "fake/fake-model")
	convContains(t, a, "750000 in")
	a.latestLimits = map[[2]string]provider.RateLimitNotice{
		{"fake", "fake-model"}: {Observed: time.Now(), Requests: provider.LimitWindow{HasRemaining: true, Remaining: 0, HasLimit: true, Limit: 60}},
	}
	submit("/limits")
	convContains(t, a, "0 remaining · limit 60")
	convContains(t, a, "advisory only")
	submit("/limits budget off")
	cfg, err = config.Load()
	require.NoError(t, err)
	require.Zero(t, cfg.Behavior.MonthlyBudgetUSD)
}
