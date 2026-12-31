package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/packetcode/packetcode/internal/config"
)

const maxConfigDiffBytes = 2 << 20

// Deliberately compare stored fields, not effective values. Loading a runtime
// config here would resolve credentials, apply defaults and mask removals.
func readConfigFields(path string, allowMissing bool) (map[string]any, bool) {
	fields := make(map[string]any)
	info, err := os.Stat(path)
	if allowMissing && errors.Is(err, os.ErrNotExist) {
		return fields, true
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxConfigDiffBytes {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxConfigDiffBytes+1))
	if err != nil || len(data) > maxConfigDiffBytes {
		return nil, false
	}
	// A syntax error may quote both the offending line and an arbitrary key.
	if _, err = toml.Decode(string(data), &fields); err != nil {
		return nil, false
	}
	return fields, true
}

func runConfigCommand(args []string, stdout, stderr io.Writer) int {
	const usage = "usage: packetcode config diff <draft.toml>\nCompare a complete draft with the saved config. No values are printed and nothing is saved."
	if len(args) > 0 && (args[len(args)-1] == "--help" || args[len(args)-1] == "-h") {
		fmt.Fprintln(stdout, usage)
		return 0
	}
	if len(args) != 2 || args[0] != "diff" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	home, err := config.ResolveHomeDir()
	if err != nil {
		fmt.Fprintln(stderr, "config diff: cannot resolve PacketCode home")
		return 1
	}
	before, ok := readConfigFields(filepath.Join(home, "config.toml"), true)
	if !ok {
		fmt.Fprintln(stderr, "config diff: cannot read saved configuration as TOML (2 MiB limit)")
		return 1
	}
	after, ok := readConfigFields(args[1], false)
	if !ok {
		fmt.Fprintln(stderr, "config diff: cannot read draft as TOML (2 MiB limit)")
		return 1
	}
	var lines []string
	compareFields(&lines, reflect.TypeFor[config.Config](), "", before, after)
	if len(lines) == 0 {
		fmt.Fprintln(stdout, "No stored fields changed.")
		return 0
	}
	fmt.Fprintln(stdout, "Draft changes (values and custom names hidden, nothing saved)")
	for _, line := range lines {
		fmt.Fprintln(stdout, line)
	}
	return 0
}

// Use only labels from the compiled schema. User-controlled map keys can
// themselves contain credentials. Collections like headers, env and hook
// arrays are compared as a unit, including unknown fields.
func compareFields(lines *[]string, schema reflect.Type, prefix string, before, after map[string]any) {
	var keys []string
	for k := range before {
		keys = append(keys, k)
	}
	for k := range after {
		if _, ok := before[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for i, k := range keys {
		x, had := before[k]
		y, has := after[k]
		if reflect.DeepEqual(x, y) {
			continue
		}
		name := "<unknown>"
		var child reflect.Type
		if schema.Kind() == reflect.Map {
			name = fmt.Sprintf("#%d", i+1)
			child = schema.Elem()
		} else {
			for f := range schema.Fields() {
				tag, _, _ := strings.Cut(f.Tag.Get("toml"), ",")
				if tag != "" && tag == k {
					name, child = tag, f.Type
					break
				}
			}
		}
		path := prefix + name
		left, ls := x.(map[string]any)
		right, rs := y.(map[string]any)
		if child != nil && (child.Kind() == reflect.Struct || (child.Kind() == reflect.Map && child.Elem().Kind() == reflect.Struct)) &&
			(ls || !had) && (rs || !has) && (len(left)+len(right) > 0) {
			compareFields(lines, child, path+".", left, right)
			continue
		}
		change := "changed"
		if !had {
			change = "added"
		} else if !has {
			change = "removed"
		}
		*lines = append(*lines, change+" "+path)
	}
}
