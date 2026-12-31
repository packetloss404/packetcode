package app

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/packetcode/packetcode/internal/agent"
)

// ParseSlashCommand inspects a raw input line and, if it starts with "/"
// and names a recognised verb, returns the command name (without the
// leading slash) and its whitespace-split arguments. Unknown commands
// return ok=false and are handled separately from escaped // prompts.
func ParseSlashCommand(text string) (cmd string, args []string, ok bool) {
	return NewBuiltinSlashRegistry().Parse(text)
}

func parseSlashCommandFields(text string) (cmd string, args []string, ok bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || !strings.HasPrefix(trimmed, "/") {
		return "", nil, false
	}
	body := strings.TrimPrefix(trimmed, "/")
	// A leading slash and a later word on another line must never dispatch
	// a command such as /exit. The verb must touch its slash.
	if body == "" || strings.IndexFunc(body, unicode.IsSpace) == 0 {
		return "", nil, false
	}
	fields := strings.Fields(body)
	return fields[0], fields[1:], true
}

func bareSlashVerb(text string) bool {
	return strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "//") &&
		strings.IndexFunc(text, unicode.IsSpace) < 0
}

func slashCommandText(text string) bool {
	trimmed := strings.TrimSpace(text)
	return strings.HasPrefix(trimmed, "/") && !strings.HasPrefix(trimmed, "//")
}

func escapedSlashPrompt(text string) (string, bool) {
	trimmed := strings.TrimLeftFunc(text, unicode.IsSpace)
	if !strings.HasPrefix(trimmed, "//") {
		return "", false
	}
	return text[:len(text)-len(trimmed)] + trimmed[1:], true
}

func slashCommandArguments(text, cmd string) string {
	trimmed := strings.TrimSpace(text)
	body := strings.TrimPrefix(trimmed, "/")
	if body == cmd {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(body, cmd))
}

// ParseSpawnFlags handles the argument tail of a /spawn command. Accepted
// flags (in any order, preceding the prompt):
//
//	--provider <slug>
//	--model    <id>
//	--computer <name>
//	--write
//
// After the optional -- separator or the first non-flag token, preserve
// prompt tokens even if they look like flags.
func ParseSpawnFlags(args []string) (provSlug, modelID string, allowWrite bool, prompt string, err error) {
	opts, err := ParseSpawnOptions(args)
	return opts.Provider, opts.Model, opts.AllowWrite, opts.Prompt, err
}

// SpawnOptions is the complete placement/model tail accepted by /spawn.
// ParseSpawnFlags remains as a compatibility wrapper for callers that do not
// need the Packet Computer selector.
type SpawnOptions struct {
	Provider   string
	Model      string
	Computer   string
	AllowWrite bool
	Prompt     string
}

// ParseSpawnOptions parses /spawn flags, including an optional Packet
// Computer name. Flags must precede the prompt; once prompt text starts,
// later flag-looking tokens are preserved verbatim. Use -- to end options
// explicitly when a prompt itself starts with a long option.
func ParseSpawnOptions(args []string) (SpawnOptions, error) {
	return parseSpawnOptions(args, "")
}

func parseSpawnOptions(args []string, raw string) (SpawnOptions, error) {
	// Only the command line may select write mode or a destination.
	// The slash dispatcher split all lines into fields, so recover the
	// actual option boundary before interpreting any flags or values.
	var tail string
	if raw != "" {
		tail = strings.TrimPrefix(strings.TrimLeftFunc(raw, unicode.IsSpace), "/spawn")
		head := tail
		if end := strings.IndexAny(head, "\r\n"); end >= 0 {
			head = head[:end]
		}
		args = strings.Fields(head)
	}
	var opts SpawnOptions
	var rest []string
	i := 0
	for i < len(args) {
		a := args[i]
		switch a {
		case "--provider", "--model", "--computer":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" || strings.HasPrefix(args[i+1], "--") {
				return SpawnOptions{}, fmt.Errorf("%s requires a value", a)
			}
			switch a {
			case "--provider":
				opts.Provider = args[i+1]
			case "--model":
				opts.Model = args[i+1]
			case "--computer":
				opts.Computer = args[i+1]
			}
			i += 2
		case "--write":
			opts.AllowWrite = true
			i++
		case "--":
			rest = args[i+1:]
			i = len(args)
		default:
			// A typo in the requested model or destination must not
			// start a paid job on the default model or local machine.
			// Separators (---) and unsplit Agent View drafts remain prose.
			if strings.HasPrefix(a, "--") && !strings.HasPrefix(a, "---") && strings.IndexFunc(a, unicode.IsSpace) < 0 {
				return SpawnOptions{}, fmt.Errorf("unknown spawn option %q, use -- before a literal prompt", a)
			}
			// First non-flag token starts the prompt. Everything after
			// it is also part of the prompt, even if it looks like a
			// flag — matches the spec's "flag-then-prompt" simplicity.
			rest = args[i:]
			i = len(args)
		}
	}
	opts.Prompt = strings.TrimSpace(strings.Join(rest, " "))
	if raw != "" {
		// Consume only the recognized flag fields. Keep all whitespace after
		// the first line break, including indentation on the first task line.
		for _, field := range args[:len(args)-len(rest)] {
			tail = strings.TrimPrefix(strings.TrimLeftFunc(tail, unicode.IsSpace), field)
		}
		tail = strings.TrimLeft(tail, " \t")
		tail = strings.TrimPrefix(tail, "\r")
		opts.Prompt = strings.TrimPrefix(tail, "\n")
	}
	if strings.TrimSpace(opts.Prompt) == "" {
		return SpawnOptions{}, errors.New("prompt is required")
	}
	return opts, nil
}

const defaultCompactKeep = agent.DefaultCompactKeep

// parseCompactFlags reads the optional `--keep <N>` flag for /compact.
// Default keep is 10. Extra positional tokens are an error so typos like
// "/compact 5" (missing --keep) don't silently succeed.
func parseCompactFlags(args []string) (keep int, err error) {
	keep = defaultCompactKeep
	i := 0
	for i < len(args) {
		switch args[i] {
		case "--keep":
			if i+1 >= len(args) {
				return 0, errors.New("--keep requires a value")
			}
			n, convErr := strconv.Atoi(args[i+1])
			if convErr != nil {
				return 0, fmt.Errorf("--keep must be a positive integer")
			}
			if n <= 0 {
				return 0, fmt.Errorf("--keep must be a positive integer")
			}
			keep = n
			i += 2
		default:
			return 0, fmt.Errorf("unexpected argument %q", args[i])
		}
	}
	return keep, nil
}

// parseSessionsArgs parses the /sessions argument tail. Accepted shapes:
//
//	<nothing>
//	health
//	resume <id>
//	rename <name>
//	delete <id>
//	delete <id> --yes
//
// The handler resolves <id> to a full session ID; this parser only cares
// about shape.
func parseSessionsArgs(args []string) (sub, id, name string, yes bool, err error) {
	if len(args) == 0 {
		return "", "", "", false, nil
	}
	sub = args[0]
	if sub == "health" {
		if len(args) != 1 {
			return "", "", "", false, fmt.Errorf("usage /sessions health")
		}
		return sub, "", "", false, nil
	}
	if sub != "resume" && sub != "rename" && sub != "delete" {
		return "", "", "", false, fmt.Errorf("unknown subcommand %q (want \"health\", \"resume\", \"rename\", or \"delete\")", sub)
	}
	if sub == "rename" {
		name = strings.TrimSpace(strings.Join(args[1:], " "))
		if name == "" {
			return "", "", "", false, fmt.Errorf("rename: missing session name")
		}
		return sub, "", name, false, nil
	}
	if len(args) < 2 {
		return "", "", "", false, fmt.Errorf("%s: missing session id", sub)
	}
	id = args[1]
	for _, a := range args[2:] {
		switch a {
		case "--yes":
			yes = true
		default:
			return "", "", "", false, fmt.Errorf("unexpected argument %q", a)
		}
	}
	return sub, id, "", yes, nil
}

func parseQueueArgs(args []string) (sub string, index int, err error) {
	if len(args) == 0 {
		return "", 0, nil
	}
	switch args[0] {
	case "clear", "pause", "resume":
		if len(args) > 1 {
			return "", 0, fmt.Errorf("unexpected argument %q", args[1])
		}
		return args[0], 0, nil
	case "list":
		if len(args) == 1 {
			return "list", 1, nil
		}
		fallthrough
	case "drop", "take", "edit", "move":
		if len(args) < 2 {
			return "", 0, fmt.Errorf("%s: missing queue index", args[0])
		}
		if args[0] == "move" && len(args) != 3 {
			return "", 0, errors.New("use /queue move <from> <to>")
		}
		if len(args) > 2 && args[0] != "edit" && args[0] != "move" {
			return "", 0, fmt.Errorf("unexpected argument %q", args[2])
		}
		n, convErr := strconv.Atoi(args[1])
		if convErr != nil || n <= 0 {
			return "", 0, fmt.Errorf("%s index must be a positive integer", args[0])
		}
		return args[0], n, nil
	default:
		return "", 0, fmt.Errorf("unknown subcommand %q (use list, pause, resume, edit, move, take, drop or clear)", args[0])
	}
}

// parseCostArgs parses the /cost argument tail. Accepted shapes:
//
//	<nothing>
//	reset
//	reset --yes
func parseCostArgs(args []string) (reset, yes bool, err error) {
	if len(args) == 0 {
		return false, false, nil
	}
	if args[0] != "reset" {
		return false, false, fmt.Errorf("use /cost [receipts [n]|catalog|refresh|reset --yes]")
	}
	reset = true
	for _, a := range args[1:] {
		switch a {
		case "--yes":
			yes = true
		default:
			return false, false, fmt.Errorf("unexpected argument %q", a)
		}
	}
	return reset, yes, nil
}

// parseMCPArgs parses the /mcp argument tail. Accepted shapes:
//
//	<nothing>             — list configured servers
//	logs <name>           — tail the named server's stderr log
//	status <name>         — show server health/config detail
//	tools <name>          — list tools exposed by one server
//	restart <name>        — reconnect one server process
//	select [all|none|…]   — inspect or replace the chat's MCP aliases
//	budget [N|off]        — inspect or change the chat's schema token cap
func parseMCPArgs(args []string) (sub, name string, err error) {
	if len(args) == 0 {
		return "", "", nil
	}
	switch args[0] {
	case "select", "budget":
		// These act on the session, not one server. Preserve every alias
		// for validation against the registered tools before saving.
		return args[0], "", nil
	case "logs", "status", "tools", "restart":
		if len(args) < 2 {
			return "", "", fmt.Errorf("%s requires a server name", args[0])
		}
		if len(args) > 2 {
			return "", "", fmt.Errorf("unexpected argument %q", args[2])
		}
		return args[0], args[1], nil
	default:
		return "", "", fmt.Errorf("unknown subcommand %q", args[0])
	}
}

// parseTrustArgs parses the /trust argument tail. Accepted shapes:
//
//	<nothing>      — query current state
//	on             — enable trust mode
//	off            — disable trust mode
//
// When args is empty, set=false; otherwise set=true and value encodes
// the on/off choice.
func parseTrustArgs(args []string) (set, value bool, err error) {
	if len(args) == 0 {
		return false, false, nil
	}
	switch args[0] {
	case "on":
		if len(args) > 1 {
			return false, false, fmt.Errorf("unexpected argument %q", args[1])
		}
		return true, true, nil
	case "off":
		if len(args) > 1 {
			return false, false, fmt.Errorf("unexpected argument %q", args[1])
		}
		return true, false, nil
	default:
		return false, false, fmt.Errorf("unknown value %q (want \"on\" or \"off\")", args[0])
	}
}
