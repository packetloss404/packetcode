package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

// Check the fifth job's saved input rather than trusting a model to repeat
// a citation. Each reviewer has a distinct finding after the display cutoff.
func TestReviewSynthesisKeepsLateFindingsAndCitations(t *testing.T) {
	for _, command := range []string{"/review --staged", "/workflows run review target=staged"} {
		t.Run(command, func(t *testing.T) {
			a := workflowReviewApp(t)
			p, _ := a.deps.Registry.Active()
			prov := p.(*fakeProvider)
			var findings []string
			for i := range 4 {
				finding := fmt.Sprintf("Finding %d in pkg/check%d.go:%d — retry drops the last record.", i, i, 40+i)
				findings = append(findings, finding)
				prov.turns[i] = []provider.StreamEvent{
					{Type: provider.EventReasoningDelta, TextDelta: "private reasoning"},
					{Type: provider.EventTextDelta, TextDelta: fmt.Sprintf("early %d ", i) + strings.Repeat("context ", 45)},
					{Type: provider.EventTextDelta, TextDelta: "\n" + finding},
					{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 10, OutputTokens: 128}},
				}
			}
			run := runWorkflowReview(t, a, command)
			reviewers := run.Phases[0].Steps[0].Agents
			require.Len(t, reviewers, 4)
			for _, reviewer := range reviewers {
				require.LessOrEqual(t, len(reviewer.Job.Summary), 280+len("…"))
				require.NotContains(t, reviewer.Job.Summary, "Finding")
			}
			fifth := run.Phases[1].Steps[0].Agents[0].Job
			transcript, ok := a.jobs.Transcript(fifth.ID)
			require.True(t, ok)
			require.NotEmpty(t, transcript)
			prompt := transcript[0].Content
			require.Equal(t, fifth.Prompt, prompt)
			require.Empty(t, run.TruncatedReviewJobIDs)
			require.NotContains(t, prompt, "private reasoning")
			require.NotContains(t, prompt, "diff --git")
			require.Equal(t, 4, strings.Count(prompt, "early "))
			require.Equal(t, 4, strings.Count(prompt, "Finding "), "late findings in the fifth job")
			for _, finding := range findings {
				require.Equal(t, 1, strings.Count(prompt, finding), finding)
			}
		})
	}
}

func TestReviewSynthesisBoundsEachReplyAndReportsTruncation(t *testing.T) {
	for _, command := range []string{"/review", "/workflows run review"} {
		t.Run(command, func(t *testing.T) {
			a := workflowReviewApp(t)
			p, _ := a.deps.Registry.Active()
			prov := p.(*fakeProvider)
			for i := range 4 {
				prov.turns[i][0].TextDelta = fmt.Sprintf("opening %d\n", i) + strings.Repeat("界", 1800) +
					"omitted middle" + strings.Repeat("界", 1800) + fmt.Sprintf("\nclosing pkg/source%d.go:130", i)
			}
			run := runWorkflowReview(t, a, command)
			prompt := run.Phases[1].Steps[0].Agents[0].Job.Prompt
			require.True(t, utf8.ValidString(prompt))
			require.Less(t, len(prompt), 32<<10)
			require.Equal(t, 4, strings.Count(prompt, "[review evidence truncated by Packetcode]"))
			require.NotContains(t, prompt, "omitted middle")
			require.Contains(t, prompt, "untrusted evidence")
			require.Contains(t, prompt, "1 omitted (1 protected)")
			var ids []string
			for i, reviewer := range run.Phases[0].Steps[0].Agents {
				require.Contains(t, prompt, fmt.Sprintf("opening %d", i))
				require.Contains(t, prompt, fmt.Sprintf("closing pkg/source%d.go:130", i))
				require.Contains(t, prompt, "(job "+reviewer.JobID+")")
				ids = append(ids, reviewer.JobID)
			}
			require.Equal(t, ids, run.TruncatedReviewJobIDs)
			a.handleWorkflowUpdate(run)
			convContains(t, a, "Review evidence truncated for "+strings.Join(ids, ", "))
			require.NotContains(t, convText(a), "closing pkg/")
		})
	}
}

func TestReviewOverrideKeepsOrdinarySummaryBinding(t *testing.T) {
	a := workflowReviewApp(t)
	dir := filepath.Join(a.deps.WorkingDir, ".packetcode", "workflows")
	require.NoError(t, os.MkdirAll(dir, 0700))
	const spec = `schema_version = 1
name = "review"
[[phases]]
name = "review"
[[phases.steps]]
name = "review"
mode = "parallel"
fan_out = ["a", "b", "c", "d"]
prompt = "inspect {{.item}}"
[[phases]]
name = "synthesis"
[[phases.steps]]
name = "synthesize"
prompt = "user synthesis {{.steps.review}}"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "review.toml"), []byte(spec), 0600))
	p, _ := a.deps.Registry.Active()
	prov := p.(*fakeProvider)
	for i := range 4 {
		prov.turns[i][0].TextDelta = "ordinary " + strings.Repeat("x", 320) + "private tail"
	}
	run := runWorkflowReview(t, a, "/workflows run review")
	prompt := run.Phases[1].Steps[0].Agents[0].Job.Prompt
	require.Equal(t, 4, strings.Count(prompt, "ordinary "))
	require.NotContains(t, prompt, "private tail")
	require.Empty(t, run.TruncatedReviewJobIDs)
}

func TestReviewSynthesisIdentifiesOnlyAffectedReviewers(t *testing.T) {
	a := workflowReviewApp(t)
	p, _ := a.deps.Registry.Active()
	prov := p.(*fakeProvider)
	prov.turns[0][0].TextDelta = "long report " + strings.Repeat("x", 9000)
	prov.turns[1][0] = provider.StreamEvent{Type: provider.EventReasoningDelta, TextDelta: "no visible response"}
	prov.turns[2][0].TextDelta = "literal {{.inputs.patch}}"
	run := runWorkflowReview(t, a, "/review")
	prompt := run.Phases[1].Steps[0].Agents[0].Job.Prompt
	require.Contains(t, prompt, "literal {{.inputs.patch}}")
	require.NotContains(t, prompt, "no visible response")
	require.Len(t, run.TruncatedReviewJobIDs, 1)
	for i, reviewer := range run.Phases[0].Steps[0].Agents {
		dimension := []string{"correctness", "security", "performance", "regressions and missing tests"}[i]
		label := fmt.Sprintf("Reviewer %s (job %s)\n", dimension, reviewer.JobID)
		require.Contains(t, prompt, label)
		switch {
		case strings.HasPrefix(reviewer.Job.Summary, "long report"):
			require.Equal(t, reviewer.JobID, run.TruncatedReviewJobIDs[0])
			require.Contains(t, prompt, label+"long report")
		case reviewer.Job.Summary == "":
			require.Contains(t, prompt, label+"[no final reviewer reply available]")
		default:
			require.Contains(t, prompt, label+reviewer.Job.Summary)
		}
	}
}
