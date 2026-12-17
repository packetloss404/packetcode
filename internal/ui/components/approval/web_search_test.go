package approval

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/tools"
)

func TestWebSearchApproval(t *testing.T) {
	tool := tools.NewWebSearchTool("brave-subscription", redact.New("private-credential"))
	out := showFor(t, tool, `{"query":"site:go.dev \"module\" and C++", "count":3}`)
	require.Contains(t, out, tools.BraveWebSearchEndpoint)
	require.Contains(t, out, `"site:go.dev \"module\" and C++"`)
	require.Contains(t, out, "Up to 3 results")
	require.Contains(t, out, "Allow all web searches this session")
	require.Contains(t, out, "may incur charges")
	require.NotContains(t, out, "brave-subscription")
	for _, invalid := range []string{
		`{"query":"\u001b[2Jhidden"}`,
		`{"query":"hidden\u202e"}`,
		`{"query":"brave-subscription"}`,
		`{"query":"private-credential"}`,
		`{"query":"hidden","url":"https://example.org"}`,
	} {
		out := showFor(t, tool, invalid)
		require.Contains(t, out, "Reject this request")
		require.NotContains(t, out, "hidden")
		require.NotContains(t, out, "private-credential")
		require.NotContains(t, out, "brave-subscription")
	}
}

func TestWebSearchApprovalNarrowWidth(t *testing.T) {
	tool := tools.NewWebSearchTool("fixture", nil)
	query := strings.Repeat("q", 588) + "private-tail"
	args, err := json.Marshal(map[string]string{"query": query})
	require.NoError(t, err)
	m := New()
	m.SetWidth(36)
	m.Show(tool, provider.ToolCall{Name: tool.Name(), Arguments: string(args)})
	text := ansi.Strip(m.View())
	for _, line := range strings.Split(text, "\n") {
		require.LessOrEqual(t, ansi.StringWidth(line), 36)
	}
	require.Contains(t, strings.Join(strings.Fields(text), ""), query)
}
