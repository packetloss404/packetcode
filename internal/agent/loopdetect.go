package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// The short window catches one stuck call. The longer guard catches cycles
// such as A, B, A, B where neither call exceeds the short-window threshold.
const (
	defaultLoopWindowTurns = 10
	defaultLoopThreshold   = 5
	maxStalledToolTurns    = 25
)

// LoopDetectionSettings builds a config from plain values, so each call site
// can translate from its own configuration without internal/agent taking a
// dependency on the config package. Zero values keep the defaults.
func LoopDetectionSettings(disabled bool, window, threshold int) LoopDetectionConfig {
	return LoopDetectionConfig{Disabled: disabled, WindowTurns: window, Threshold: threshold}
}

// LoopDetectionConfig tunes the early repeat check. Disabling that check
// still leaves the independent safeguard against prolonged stalls.
type LoopDetectionConfig struct {
	Disabled    bool
	WindowTurns int // turns retained in the sliding window
	Threshold   int // repeats tolerated inside the window before aborting
}

// toolObservation is what one completed tool call contributed to a turn: the
// tool's name, the arguments that actually ran (post approval edit — signing
// what the model asked for would let an approved edit hide a loop), and the
// authoritative content handed back to the model. Never the live chunk stream:
// a tool whose streamed bytes jitter but whose result is identical is stuck.
type toolObservation struct {
	name      string
	arguments string
	content   string
	failed    bool
}

// turnFingerprint includes tool names for the diagnostic in Job.Error.
type turnFingerprint struct {
	signature string
	names     []string
}

// loopDetector aborts a run whose tool calls have stopped making progress.
//
// The signature covers the output as well as the call, which is what keeps a
// legitimate repeat alive: polling a file while a build writes it produces
// identical calls with differing output, and differing output is progress.
//
// State belongs to a single run invocation. Hanging it off callAssembler (or
// the Agent) would leak one user turn's window into the next.
type loopDetector struct {
	windowTurns  int
	threshold    int
	recent       []string
	stalled      int
	failedRounds int
}

func newLoopDetector(cfg LoopDetectionConfig) *loopDetector {
	if cfg.Disabled {
		return &loopDetector{}
	}
	d := &loopDetector{windowTurns: cfg.WindowTurns, threshold: cfg.Threshold}
	if d.windowTurns <= 0 {
		d.windowTurns = defaultLoopWindowTurns
	}
	if d.threshold <= 0 {
		d.threshold = defaultLoopThreshold
	}
	return d
}

// observe records one completed turn and returns a non-nil error once that
// turn's signature has recurred too often inside the window. Turns that ran no
// tools carry no progress signal, so they are skipped rather than recorded —
// counting them would let interleaved chatter push a real loop out of view.
func (d *loopDetector) observe(obs []toolObservation) error {
	if d == nil || len(obs) == 0 {
		return nil
	}

	// A model can vary the arguments on every failed attempt and never
	// repeat a fingerprint. A successful call breaks this separate streak.
	d.failedRounds++
	for _, o := range obs {
		if !o.failed {
			d.failedRounds = 0
			break
		}
	}
	fp := fingerprintTurn(obs)
	if d.failedRounds >= maxStalledToolTurns {
		return fmt.Errorf("loop detected: no progress after %d tool rounds with no successful calls (latest: %s)", d.failedRounds, strings.Join(fp.names, ", "))
	}
	// Compare with *previous* rounds before inserting this one. A new
	// argument, tool or result resets the stall count, even on round 25.
	previous := d.recent[max(0, len(d.recent)-maxStalledToolTurns):]
	if slices.Contains(previous, fp.signature) {
		d.stalled++
		if d.stalled >= maxStalledToolTurns {
			return fmt.Errorf("loop detected: no progress for %d tool rounds, each repeated recent calls and results (latest: %s)", d.stalled, strings.Join(fp.names, ", "))
		}
	} else {
		d.stalled = 0
	}

	d.recent = append(d.recent, fp.signature)
	keep := max(d.windowTurns, maxStalledToolTurns)
	if len(d.recent) > keep {
		d.recent = d.recent[len(d.recent)-keep:]
	}
	if d.windowTurns == 0 {
		return nil
	}
	window := d.recent[max(0, len(d.recent)-d.windowTurns):]
	repeats := 0
	for _, prev := range window {
		if prev == fp.signature {
			repeats++
		}
	}
	if repeats <= d.threshold {
		return nil
	}
	// "was called" rather than "ran": a call the policy or the user keeps
	// refusing never runs, and is just as stuck.
	return fmt.Errorf("loop detected: %s was called %d times in the last %d tool turns with identical arguments and identical output, so this run was stopped for making no progress — check whether the target exists or change the approach before retrying",
		strings.Join(fp.names, ", "), repeats, len(window))
}

// fingerprintTurn hashes the turn's (name, executed arguments, result) triples.
// Triples are sorted so a model reordering its parallel calls between turns
// does not read as fresh work, and every field is length-prefixed so no
// combination of values can be rearranged into another turn's digest.
func fingerprintTurn(obs []toolObservation) turnFingerprint {
	triples := make([]string, 0, len(obs))
	seen := make(map[string]struct{}, len(obs))
	names := make([]string, 0, len(obs))
	for _, o := range obs {
		triples = append(triples, lengthPrefixed(o.name)+lengthPrefixed(o.arguments)+lengthPrefixed(o.content))
		if _, dup := seen[o.name]; !dup {
			seen[o.name] = struct{}{}
			names = append(names, o.name)
		}
	}
	sort.Strings(triples)
	sort.Strings(names)

	h := sha256.New()
	for _, t := range triples {
		h.Write([]byte(t))
	}
	return turnFingerprint{signature: hex.EncodeToString(h.Sum(nil)), names: names}
}

func lengthPrefixed(s string) string {
	return strconv.Itoa(len(s)) + ":" + s
}
