package doctor

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestModelReportUsesOnlyKnownIdentifiersAndLabels(t *testing.T) {
	const private = "secret-sentinel"
	r := Report{
		Version: private, CWD: private, Commit: private, EffectiveHome: private,
		HomeSource: private, Platform: private, Status: private,
	}
	for _, c := range []Check{
		{ID: "config.validation", Section: private, Status: Warn},
		{ID: "permissions.profile", Section: "permissions", Status: private},
		{ID: "config." + private, Section: "config", Status: Fail},
		{ID: "providers." + private, Section: "providers", Status: Fail},
		{ID: "mcp." + private, Section: "mcp", Status: Warn},
	} {
		r.add(c.ID, c.Section, c.Status, private, private, private, private)
	}
	for range 1000 {
		r.add("mcp."+private, "mcp", OK, private, private, private, private)
	}
	projected := projectChecks(r)
	raw, err := json.Marshal(projected)
	require.NoError(t, err)
	require.NotContains(t, string(raw), private)
	require.Less(t, len(raw), 1024)
	require.Equal(t, Fail, projected.Status)
	require.Equal(t, 1, projected.Providers.Failed)
	require.Len(t, projected.Checks, 3)
	require.Equal(t, "config.validation", projected.Checks[0].ID)
	require.Equal(t, Warn, projected.Checks[0].Status)
	require.Contains(t, projected.Checks[0].Fix, "required environment")
}

func TestDoctorToolRejectsMalformedOrMutatingRequestsWithoutEcho(t *testing.T) {
	tool := &diagnosticTool{}
	for _, bad := range []string{
		"", "[]", "null", "broken", `{"check":"providers.private"}`,
		`{"check":null}`, `{"check":[1]}`, `{"check":"config","fix":"private"}`,
		`{"check":"state"}`, `{"path":"private"}`, `{"check":"project"}`,
		`{"check":"config"}{}`, strings.Repeat(" ", 300) + "{}",
	} {
		result, err := tool.Execute(t.Context(), json.RawMessage(bad))
		require.NoError(t, err)
		require.True(t, result.IsError, bad)
		require.NotContains(t, result.Content, "private")
		require.Empty(t, result.Metadata)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, err := tool.Execute(ctx, json.RawMessage("{}"))
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, result.Content)
}

func TestFilterOverlappingCheckAndSection(t *testing.T) {
	r := Report{Checks: []Check{{ID: "config.validation", Section: "config", Status: Warn}}}
	out, err := Filter(r, []string{"config", "config.validation"})
	require.NoError(t, err)
	require.Equal(t, r.Checks, out.Checks)
	require.Equal(t, Warn, out.Status)
}
