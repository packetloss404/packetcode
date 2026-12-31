package skills

import (
	"regexp"
	"strings"
	"unicode"
)

var argumentName = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_-]{0,63}$")

// parseArguments accepts [name, ...] and a YAML sequence of simple names.
// Names are completion hints only. They never become environment variables.
func (fm *Frontmatter) parseArguments(value string, lines []string) int {
	value = strings.TrimSpace(stripInlineComment(value))
	var names []string
	consumed := 0
	switch {
	case strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]"):
		if entries := strings.TrimSpace(value[1 : len(value)-1]); entries != "" {
			names = strings.Split(entries, ",")
		}
	case value == "":
		for _, line := range lines {
			name, ok := strings.CutPrefix(strings.TrimSpace(line), "- ")
			if !ok {
				break
			}
			names = append(names, stripInlineComment(name))
			consumed++
		}
	default:
		fm.Warnings = append(fm.Warnings, "arguments requires a list of names")
		return 0
	}
	for i, n := range names {
		names[i] = strings.Trim(strings.TrimSpace(n), "\"'")
		if i >= 10 || !argumentName.MatchString(names[i]) {
			fm.Warnings = append(fm.Warnings, "arguments requires up to ten simple names")
			return consumed
		}
	}
	fm.Arguments = names
	return consumed
}

// words groups single- and double-quoted arguments. No shell evaluation or
// escape expansion, including in Windows paths. Missing quotes leave the
// user's original message untouched.
func words(s string) []string {
	var out []string
	var word strings.Builder
	var quote rune
	active := false
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case unicode.IsSpace(r):
			if active {
				out = append(out, word.String())
				if len(out) == 10 {
					return out
				}
				word.Reset()
				active = false
			}
		case !active && (r == '"' || r == '\''):
			active, quote = true, r
		default:
			active = true
			word.WriteRune(r)
		}
	}
	if quote != 0 {
		return nil
	}
	if active {
		out = append(out, word.String())
	}
	return out
}

// Match the directory and positional slots together. Neither a directory
// containing "$0" nor typed text containing a variable becomes a template.
var invocationVar = regexp.MustCompile(regexp.QuoteMeta(SkillDirVar) + "|" + positionalArgRe.String())

// InvocationBlock interpolates indexed prose only in operator-owned skills.
// The caller retains the complete typed arguments after the closing marker.
// Project content cannot move a user's arguments inside its own trust label.
func (s Skill) InvocationBlock(args string) string {
	if !s.Trusted() || args == "" || !strings.Contains(s.Body, "$") {
		return s.Block()
	}
	fields := words(args)
	if len(fields) == 0 {
		return s.Block()
	}
	var b strings.Builder
	dir := s.expandVars(SkillDirVar)
	remaining := MaxBodyBytes - len(s.Body) - strings.Count(s.Body, SkillDirVar)*(len(dir)-len(SkillDirVar))
	// Walk the template once. Inserted values are never scanned again.
	var missing []string
	render := func(text string) {
		b.WriteString(invocationVar.ReplaceAllStringFunc(text, func(m string) string {
			if m == SkillDirVar {
				return dir
			}
			if len(m) != 2 {
				return m
			}
			index := int(m[1] - '0')
			if index >= len(fields) || len(fields[index]) > remaining+len(m) {
				missing = append(missing, m)
				return m
			}
			remaining += len(m) - len(fields[index])
			return fields[index]
		}))
	}
	start := 0
	for _, span := range codeRe.FindAllStringIndex(s.Body, -1) {
		render(s.Body[start:span[0]])
		b.WriteString(s.expandVars(s.Body[span[0]:span[1]]))
		start = span[1]
	}
	render(s.Body[start:])
	var notes []string
	if n, ok := bangNote(s.Body); ok {
		notes = append(notes, n)
	}
	if n, ok := placeholderNote(strings.Join(missing, " ")); ok {
		notes = append(notes, n)
	}
	return s.block(b.String(), notes)
}
