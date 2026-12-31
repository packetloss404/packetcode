package trial

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/packetcode/packetcode/internal/jobs"
)

type result struct {
	// Retain nested case names for comparison only. Names can contain private data.
	cases    map[string]bool
	Commit   string            `json:"commit"`
	Exit     int               `json:"exit"`
	Elapsed  time.Duration     `json:"elapsed_ns"`
	Tests    map[string]string `json:"tests"`
	Artifact jobs.Artifact     `json:"artifact"`
	Issue    string            `json:"issue,omitempty"`
}

type testEvent struct {
	Action, Package, Test, Output string
}

var errIncomplete = errors.New("incomplete or inconsistent named test events")

// parse receives the unedited, bounded JSON stream. Excerpts, successful
// process exit and package-level events are never evidence of a named pass.
func (p *plan) parse(r *result, raw []byte, baseline bool) (string, error) {
	var output, target strings.Builder
	packageState := ""
	r.Tests = map[string]string{}
	r.cases = map[string]bool{}
	failedChild := map[string]bool{}
	for _, name := range p.tests {
		r.Tests[name] = "missing"
	}
	for len(raw) > 0 {
		var line []byte
		line, raw, _ = bytes.Cut(raw, []byte{'\n'})
		var e testEvent
		if json.Unmarshal(line, &e) != nil || e.Package != p.pkg || packageState == "pass" || packageState == "fail" {
			return output.String(), errIncomplete
		}
		if packageState == "" {
			if e.Action != "start" || e.Test != "" {
				return output.String(), errIncomplete
			}
			packageState = "run"
			continue
		}
		name, _, sub := strings.Cut(e.Test, "/")
		if name != "" && !slices.Contains(p.tests, name) {
			return output.String(), errIncomplete
		}
		if e.Action == "output" {
			output.WriteString(e.Output)
			if name == p.tests[0] && r.Tests[name] == "run" {
				target.WriteString(e.Output)
			}
			continue
		}
		if e.Test == "" {
			if e.Action != "pass" && e.Action != "fail" {
				return output.String(), errIncomplete
			}
			packageState = e.Action
			continue
		}
		if sub {
			if r.Tests[name] != "run" {
				return output.String(), errIncomplete
			}
			// Go can report a top-level pass when one of its cases skipped.
			// Require a complete event pair for every nested case on both sides.
			done, began := r.cases[e.Test]
			if done || (!began && e.Action != "run") {
				return output.String(), errIncomplete
			}
			switch e.Action {
			case "run":
				if began {
					return output.String(), errIncomplete
				}
				r.cases[e.Test] = false
			case "pause", "cont":
			case "pass", "fail":
				r.cases[e.Test] = true
				if e.Action == "fail" {
					failedChild[name] = true
				}
			case "skip":
				return output.String(), errors.New("a selected subtest was skipped")
			default:
				return output.String(), errIncomplete
			}
			continue
		}
		switch e.Action {
		case "run":
			if r.Tests[name] != "missing" {
				return output.String(), errIncomplete
			}
			r.Tests[name] = "run"
		case "fail", "pass", "skip":
			if r.Tests[name] != "run" {
				return output.String(), errIncomplete
			}
			r.Tests[name] = e.Action
		case "pause", "cont":
			if r.Tests[name] != "run" {
				return output.String(), errIncomplete
			}
		default:
			return output.String(), errIncomplete
		}
	}
	for _, done := range r.cases {
		if !done {
			return output.String(), errIncomplete
		}
	}
	failed := false
	for _, name := range p.tests {
		switch r.Tests[name] {
		case "pass":
			if failedChild[name] {
				return output.String(), errIncomplete
			}
		case "fail":
			failed = true
		case "missing":
			return output.String(), fmt.Errorf("selected test %s did not run", name)
		case "skip":
			return output.String(), fmt.Errorf("selected test %s was skipped", name)
		default:
			return output.String(), errIncomplete
		}
	}
	if failed && (packageState != "fail" || r.Exit != 1) || !failed && (packageState != "pass" || r.Exit != 0) {
		return output.String(), errIncomplete
	}
	if baseline && p.opts.Expect != "" && !strings.Contains(target.String(), p.opts.Expect) {
		return output.String(), errors.New("baseline failure phrase absent from selected test")
	}
	return output.String(), nil
}

const (
	observedWithGuards = "Observed fail → pass with all selected guards passing"
	observedAlone      = "Observed fail → pass (no guards selected)"
)

func (p *plan) verdict(base, candidate result) string {
	if base.Issue != "" || candidate.Issue != "" || !maps.Equal(base.cases, candidate.cases) {
		return "Inconclusive"
	}
	for i, name := range p.tests {
		want := "pass"
		if i == 0 {
			want = "fail"
		}
		if base.Tests[name] != want || candidate.Tests[name] != "pass" {
			return "No qualifying transition"
		}
	}
	if len(p.tests) == 1 {
		return observedAlone
	}
	return observedWithGuards
}
