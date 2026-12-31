package jobs

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/redact"
)

func TestReviewEvidenceOnlyUsesThisRunsFinalVisibleReply(t *testing.T) {
	const secret = "synthetic-review-credential"
	m, _, err := NewManager(Config{OutputFilter: redact.New(secret)})
	require.NoError(t, err)
	group := m.NewWorkflowGroup(t.Context(), 5, 0)
	other := m.NewWorkflowGroup(t.Context(), 5, 0)
	prior := []provider.Message{
		{Role: provider.RoleUser, Content: "original patch"},
		{Role: provider.RoleAssistant, Content: "prior text", ToolCalls: []provider.ToolCall{{Name: "ask_user"}}},
		{Role: provider.RoleTool, Content: "private answer"},
	}
	final := provider.Message{
		Role: provider.RoleAssistant, Reasoning: "private reasoning",
		Content: "\x1b[31mcheck.go:400\x1b[0m " + secret + " {{.inputs.patch}}",
	}
	job := &Job{ID: "reviewer", workflow: group, State: StateCompleted, Transcript: append(prior, final), UsageUnconfirmed: true}
	m.jobs[job.ID] = job
	reply, clipped := group.ReviewEvidence(job.ID)
	require.False(t, clipped)
	require.Equal(t, agent.UnconfirmedUsage+"\ncheck.go:400 [REDACTED] {{.inputs.patch}}", reply)
	require.Equal(t, final, job.Transcript[len(prior)])

	// No search through earlier messages, other runs or nested jobs.
	assertMissing := func(g *WorkflowGroup) {
		t.Helper()
		reply, clipped := g.ReviewEvidence(job.ID)
		require.Empty(t, reply)
		require.False(t, clipped)
	}
	assertMissing(other)
	job.ParentJobID = "parent"
	assertMissing(group)
	job.ParentJobID = ""
	job.State = StateFailed
	assertMissing(group)
	job.State = StateCompleted
	job.Transcript = prior
	assertMissing(group)
	job.Transcript = prior[:2]
	assertMissing(group)
	job.Transcript = prior[:1]
	assertMissing(group)
	job.Transcript = nil
	assertMissing(group)
}

func TestReviewEvidenceBoundsFilteredUTF8(t *testing.T) {
	const secret = "synthetic-review-credential"
	m, _, err := NewManager(Config{OutputFilter: redact.New(secret)})
	require.NoError(t, err)
	group := m.NewWorkflowGroup(t.Context(), 5, 0)
	job := &Job{ID: "reviewer", workflow: group, State: StateCompleted, Transcript: []provider.Message{{Role: provider.RoleAssistant}}}
	m.jobs[job.ID] = job
	atLimit := strings.Repeat("a", maxReviewReplyBytes)
	job.Transcript[0].Content = atLimit
	reply, clipped := group.ReviewEvidence(job.ID)
	require.False(t, clipped)
	require.Equal(t, atLimit, reply)
	job.Transcript[0].Content += "b"
	reply, clipped = group.ReviewEvidence(job.ID)
	require.True(t, clipped)
	require.LessOrEqual(t, len(reply), maxReviewReplyBytes)
	require.Contains(t, reply, "truncated")

	// The key straddles the opening excerpt's cut. Redact it before
	// clipping so neither end can disclose a fragment of the credential.
	cut := strings.Index(reply, "\n")
	require.Positive(t, cut)
	job.Transcript[0].Content = strings.Repeat("a", cut-8) + secret + strings.Repeat("界", maxReviewReplyBytes) + "λ.go:32"
	reply, clipped = group.ReviewEvidence(job.ID)
	require.True(t, clipped)
	require.True(t, utf8.ValidString(reply))
	require.LessOrEqual(t, len(reply), maxReviewReplyBytes)
	require.NotContains(t, reply, "synthet")
	require.NotContains(t, reply, "credential")
	require.True(t, strings.HasSuffix(reply, "λ.go:32"))
}
