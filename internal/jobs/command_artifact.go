package jobs

import (
	"time"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

// CommandArtifact retains a bounded excerpt from a standalone command using
// the same redaction and metadata rules as a background job.
func CommandArtifact(filter *redact.Filter, seq int, args string, res tools.ToolResult) Artifact {
	a, _ := artifactFromTool(filter, seq, provider.ToolCall{Name: "execute_command", Arguments: args}, res, time.Now().UTC())
	safe := filter.Text(terminaltext.Clean(filter.Text(res.Content)))
	preview, truncated := cappedPreview(safe, maxArtifactPreview)
	a.Preview = preview
	a.Truncated = a.Truncated || truncated
	return a
}
