package trial

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func sampleEvents() []testEvent {
	return []testEvent{
		{Action: "start"},
		{Action: "run", Test: "TestRegression"},
		{Action: "output", Test: "TestRegression", Output: "expected failure"},
		{Action: "fail", Test: "TestRegression"},
		{Action: "run", Test: "TestGuard"},
		{Action: "pass", Test: "TestGuard"},
		{Action: "fail"},
	}
}

func encodeEvents(t *testing.T, events []testEvent) []byte {
	var buf bytes.Buffer
	for _, e := range events {
		if e.Package == "" {
			e.Package = "module/pkg"
		}
		require.NoError(t, json.NewEncoder(&buf).Encode(e))
	}
	return buf.Bytes()
}

func TestIncompleteEvidence(t *testing.T) {
	p := &plan{tests: []string{"TestRegression", "TestGuard"}, pkg: "module/pkg", opts: Options{Expect: "expected failure"}}
	for _, tc := range []struct {
		name string
		edit func([]testEvent) []testEvent
	}{
		{"nothing ran", func(es []testEvent) []testEvent { return []testEvent{es[0], {Action: "pass"}} }},
		{"missing guard", func(es []testEvent) []testEvent { return append(es[:4], es[6]) }},
		{"truncated", func(es []testEvent) []testEvent { return es[:6] }},
		{"duplicate", func(es []testEvent) []testEvent { return append(es, es[6]) }},
		{"skipped", func(es []testEvent) []testEvent { es[5].Action = "skip"; return es }},
		{"build failure", func(es []testEvent) []testEvent { es[0].Action = "build-fail"; return es }},
		{"misattributed phrase", func(es []testEvent) []testEvent { es[2].Test = "TestGuard"; return es }},
		{"wrong package", func(es []testEvent) []testEvent { es[4].Package = "other/pkg"; return es }},
		{"inconsistent package", func(es []testEvent) []testEvent { es[6].Action = "pass"; return es }},
		{"another named test", func(es []testEvent) []testEvent { es[2].Test = "TestSomethingElse"; return es }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := p.parse(&result{Exit: 1}, encodeEvents(t, tc.edit(sampleEvents())), true)
			require.Error(t, err)
		})
	}
	_, err := p.parse(&result{Exit: 0}, encodeEvents(t, sampleEvents()), true)
	require.Error(t, err)
}

func TestCheckBeforeTruncationAndGuardTransitions(t *testing.T) {
	p := &plan{tests: []string{"TestRegression", "TestGuard"}, pkg: "module/pkg", opts: Options{Expect: "expected failure"}}
	base := result{Exit: 1}
	candidate := result{Exit: 0}
	events := sampleEvents()
	events[2].Output = strings.Repeat("z", 64000) + "expected failure"
	_, err := p.parse(&base, encodeEvents(t, events), true)
	require.NoError(t, err)
	events[3].Action = "pass"
	events[6].Action = "pass"
	_, err = p.parse(&candidate, encodeEvents(t, events), false)
	require.NoError(t, err)
	require.Contains(t, p.verdict(base, candidate), "Observed")
	base.Tests["TestGuard"] = "fail"
	require.NotContains(t, p.verdict(base, candidate), "Observed")
	base.Tests["TestGuard"] = "pass"
	candidate.Tests["TestGuard"] = "fail"
	require.NotContains(t, p.verdict(base, candidate), "Observed")
	candidate.Issue = "timeout"
	require.Equal(t, "Inconclusive", p.verdict(base, candidate))
}

func TestWithoutGuardsClaimsOnlySelectedTransition(t *testing.T) {
	p := &plan{tests: []string{"TestRegression"}}
	require.Equal(t, observedAlone, p.verdict(result{Tests: map[string]string{"TestRegression": "fail"}}, result{Tests: map[string]string{"TestRegression": "pass"}}))
}
