package permissions

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/packetcode/packetcode/internal/config"
)

type Decision string

const (
	DecisionAllow Decision = "allow"
	DecisionAsk   Decision = "ask"
	DecisionDeny  Decision = "deny"

	ActionAllow = DecisionAllow
	ActionAsk   = DecisionAsk
	ActionDeny  = DecisionDeny
)

type Profile string

const (
	ProfileSafe Profile = "safe"
	ProfileAsk  Profile = "ask"
	ProfileEdit Profile = "edit"
	ProfileAuto Profile = "auto"
	ProfileFull Profile = "full"
)

type Rule struct {
	Remote          RemoteTarget
	Tool            string
	Decision        Decision
	Reason          string
	Command         string
	CommandPrefix   []string
	CommandContains string
	commandRegex    *regexp.Regexp
	DenyFloor       bool
	Background      bool // Remembered session grants distinguish shell lifetimes.
	profileSetting  bool // Selected profile or legacy inline default, not a global rule.
}

type Request struct {
	Remote           RemoteTarget
	ToolName         string
	RequiresApproval bool
	Params           json.RawMessage
}

type Result struct {
	Decision Decision
	Profile  Profile
	Reason   string
	Rule     *Rule
}

type Policy struct {
	profile Profile
	rules   []Rule
}

func New(cfg config.PermissionConfig) (*Policy, error) {
	profileName := strings.TrimSpace(cfg.Profile)
	if profileName == "" {
		profileName = "balanced"
	}

	profile, rules, err := configProfile(profileName, cfg)
	if err != nil {
		return nil, err
	}
	for i := range rules {
		rules[i].profileSetting = true
	}
	for _, rule := range cfg.Rules {
		converted := Rule{
			Tool:          strings.TrimSpace(rule.Tool),
			Decision:      NormalizeDecision(Decision(rule.Action)),
			Reason:        strings.TrimSpace(rule.Reason),
			Command:       strings.TrimSpace(rule.Command),
			CommandPrefix: append([]string(nil), rule.CommandPrefix...),
		}
		if converted.Tool == "" {
			return nil, fmt.Errorf("permission rule missing tool")
		}
		if !validDecision(converted.Decision) {
			return nil, fmt.Errorf("permission rule for %s has invalid action %q", converted.Tool, rule.Action)
		}
		// Partial text can match one benign fragment of a compound program.
		// Never let that authorize the rest of the command.
		if rule.CommandContains != nil || rule.CommandRegex != nil {
			if (rule.CommandContains != nil && *rule.CommandContains == "") ||
				(rule.CommandRegex != nil && *rule.CommandRegex == "") {
				return nil, fmt.Errorf("command_contains and command_regex must not be empty")
			}
			if converted.Tool != "execute_command" || converted.Decision == DecisionAllow {
				return nil, fmt.Errorf("command_contains and command_regex require an execute_command ask or deny rule")
			}
			if rule.Command != "" || rule.CommandPrefix != nil || (rule.CommandContains != nil && rule.CommandRegex != nil) {
				return nil, fmt.Errorf("use only one command selector per permission rule")
			}
			if rule.CommandContains != nil {
				converted.CommandContains = *rule.CommandContains
			} else {
				re, err := regexp.Compile(*rule.CommandRegex)
				if err != nil {
					return nil, fmt.Errorf("invalid command_regex for execute_command")
				}
				converted.commandRegex = re
			}
		}
		converted.DenyFloor = converted.Decision == DecisionDeny
		rules = append(rules, converted)
	}

	// Backward-compatible inline overrides from the early permission
	// config shape: [permissions] default/tools.
	if strings.TrimSpace(cfg.Default) != "" {
		decision := NormalizeDecision(Decision(cfg.Default))
		if !validDecision(decision) {
			return nil, fmt.Errorf("permissions.default has invalid action %q", cfg.Default)
		}
		rules = append(rules, Rule{Tool: "*", Decision: decision, Reason: "inline default", profileSetting: true})
	}
	toolKeys := make([]string, 0, len(cfg.Tools))
	for tool := range cfg.Tools {
		toolKeys = append(toolKeys, tool)
	}
	sortRuleKeys(toolKeys)
	for _, tool := range toolKeys {
		action := cfg.Tools[tool]
		decision := NormalizeDecision(Decision(action))
		if !validDecision(decision) {
			return nil, fmt.Errorf("permission rule for %s has invalid action %q", tool, action)
		}
		rules = append(rules, Rule{Tool: tool, Decision: decision, Reason: "inline tool rule", DenyFloor: decision == DecisionDeny})
	}

	return &Policy{profile: profile, rules: rules}, nil
}

func DefaultPolicy() *Policy {
	p, _ := New(config.PermissionConfig{Profile: "balanced"})
	return p
}

func Must(cfg config.PermissionConfig) *Policy {
	p, err := New(cfg)
	if err != nil {
		panic(err)
	}
	return p
}

func (p *Policy) Profile() Profile {
	if p == nil || p.profile == "" {
		return ProfileAsk
	}
	return p.profile
}

func (p *Policy) Rules() []Rule {
	if p == nil || len(p.rules) == 0 {
		return nil
	}
	out := make([]Rule, len(p.rules))
	copy(out, p.rules)
	return out
}

func (p *Policy) Decide(req Request) Result {
	if p == nil {
		p = DefaultPolicy()
	}
	profile := p.Profile()
	if profile == ProfileSafe && (req.Remote.Origin != "" || !readOnlyTool(req.ToolName)) {
		return Result{Decision: DecisionDeny, Profile: profile, Reason: "safe profile denies non-read-only tools"}
	}
	var result Result
	if rule, outcome := p.matchingRule(req); outcome != prefixNoMatch {
		result = Result{
			Decision: rule.Decision,
			Profile:  profile,
			Reason:   firstNonEmpty(rule.Reason, "permission rule matched "+rule.Tool),
			Rule:     &rule,
		}
		if outcome == prefixIndeterminate {
			result.Reason = firstNonEmpty(rule.Reason, "ask rule for "+rule.Tool) + " (rule may apply to this command)"
		}
	} else {
		decision, reason := profileDecision(profile, req)
		result = Result{Decision: decision, Profile: profile, Reason: reason}
	}
	// A deny floor that could not be evaluated must not read as "not denied".
	// Escalation only tightens: an allow becomes an approval prompt, while ask
	// and deny are already at least as restrictive and are left alone.
	//
	// This applies to an allow that came from a rule as much as to one that
	// came from the profile. A session allow for execute_command, or a trusted
	// skill's allowed-tools grant, must not switch the floor off: an explicit
	// deny is never weakened by a later allow, and "we could not tell" is not
	// "not denied".
	if result.Decision == DecisionAllow {
		if rule, ok := p.denyFloorIndeterminate(req); ok {
			result.Decision = DecisionAsk
			result.Reason = "deny rule " + describeDenyFloor(rule) + " may apply to this command; approval required"
			result.Rule = &rule
		}
	}
	// The HTTP contract allows one call at a time. Only the interactive
	// "remember" action can create an exact, destination-bound exception.
	if req.Remote.Origin != "" && result.Decision == DecisionAllow &&
		(result.Rule == nil || result.Rule.Remote != req.Remote || result.Rule.Tool != req.ToolName) {
		return Result{Decision: DecisionAsk, Profile: profile, Reason: "remote MCP requires approval for this call"}
	}
	return result
}

func describeDenyFloor(rule Rule) string {
	if len(rule.CommandPrefix) > 0 {
		return "for " + rule.Tool + " " + strings.Join(rule.CommandPrefix, " ")
	}
	return "for " + rule.Tool
}

func (p *Policy) WithProfile(profile Profile) *Policy {
	normalized := NormalizeProfile(profile)
	if err := validateProfile(normalized); err != nil {
		return p
	}
	out := &Policy{profile: normalized}
	if p != nil {
		out.rules = p.Rules()
	}
	return out
}

// KeepsLimits reports whether next is at least as strict as p for every
// request. It may refuse an equally strict policy, never accept a looser one.
// Full allows by default, so any other profile is stricter. Dropping an allow
// rule only tightens. Every ask and deny must remain in the same order, and
// next must not add rules of its own: a later allow would override them.
func (p *Policy) KeepsLimits(next *Policy) bool {
	if p.Profile() != ProfileFull && p.Profile() != next.Profile() {
		return false
	}
	rest := next.Rules()
	for _, rule := range p.Rules() {
		if len(rest) > 0 && reflect.DeepEqual(rule, rest[0]) {
			rest = rest[1:]
		} else if rule.Decision != DecisionAllow {
			return false
		}
	}
	return len(rest) == 0
}

func (p *Policy) WithRule(tool string, decision Decision) *Policy {
	out := &Policy{profile: ProfileAsk}
	if p != nil {
		out.profile = p.Profile()
		out.rules = p.Rules()
	}
	out.rules = append(out.rules, Rule{
		Tool:      strings.TrimSpace(tool),
		Decision:  NormalizeDecision(decision),
		Reason:    "session rule",
		DenyFloor: NormalizeDecision(decision) == DecisionDeny,
	})
	return out
}

// WithCommandPrefixRule returns a copy with an execute_command prefix rule.
// Prefix rules are intended for explicit configuration, not remembered
// approvals: shell syntax makes inferred command families unsafe.
func (p *Policy) WithCommandPrefixRule(prefix []string, decision Decision) *Policy {
	out := &Policy{profile: ProfileAsk}
	if p != nil {
		out.profile = p.Profile()
		out.rules = p.Rules()
	}
	trimmed := make([]string, 0, len(prefix))
	for _, field := range prefix {
		if field = strings.TrimSpace(field); field != "" {
			trimmed = append(trimmed, field)
		}
	}
	if len(trimmed) == 0 {
		return out
	}
	out.rules = append(out.rules, Rule{
		Tool:          "execute_command",
		CommandPrefix: trimmed,
		Decision:      NormalizeDecision(decision),
		Reason:        "session rule",
		DenyFloor:     NormalizeDecision(decision) == DecisionDeny,
	})
	return out
}

// WithCommandRule returns a copy with an execute_command rule that matches the
// complete shell program byte-for-byte.
func (p *Policy) WithCommandRule(command string, decision Decision) *Policy {
	return p.WithShellRule(command, decision, false)
}

// WithShellRule restricts a remembered allow to the requested command lifetime.
// Denials always cover both foreground and background invocations.
func (p *Policy) WithShellRule(command string, decision Decision, background bool) *Policy {
	out := &Policy{profile: ProfileAsk}
	if p != nil {
		out.profile = p.Profile()
		out.rules = p.Rules()
	}
	if command == "" {
		return out
	}
	out.rules = append(out.rules, Rule{
		Tool:       "execute_command",
		Command:    command,
		Background: background,
		Decision:   NormalizeDecision(decision),
		Reason:     "session rule",
		DenyFloor:  NormalizeDecision(decision) == DecisionDeny,
	})
	return out
}

func (p *Policy) SummaryLines() []string {
	profile := p.Profile()
	lines := []string{
		"profile: " + ProfileConfigName(profile),
		"summary: " + ProfileSummary(profile),
	}
	for _, rule := range p.Rules() {
		detail := fmt.Sprintf("rule: %s -> %s", rule.Tool, rule.Decision)
		if rule.Remote.Origin != "" {
			detail += " at " + rule.Remote.Origin + " (" + rule.Remote.Server + "/" + rule.Remote.Name + ")"
		}
		if len(rule.CommandPrefix) > 0 {
			detail += " for command prefix " + strings.Join(rule.CommandPrefix, " ")
		}
		if rule.Command != "" {
			detail += " when command equals " + rule.Command
			if rule.Background {
				detail += " (background)"
			}
		}
		if kind := rule.CommandPatternKind(); kind != "" {
			detail += " for command " + kind
		}
		if rule.DenyFloor {
			detail += " (deny floor)"
		}
		lines = append(lines, detail)
	}
	return lines
}

func (p *Policy) matchingRule(req Request) (Rule, prefixOutcome) {
	for i := len(p.rules) - 1; i >= 0; i-- {
		rule := p.rules[i]
		if rule.DenyFloor && denyRuleOutcome(rule, req) == prefixMatch {
			return rule, prefixMatch
		}
	}
	for i := len(p.rules) - 1; i >= 0; i-- {
		rule := p.rules[i]
		if outcome := orderedRuleOutcome(rule, req); outcome != prefixNoMatch {
			return rule, outcome
		}
	}
	return Rule{}, prefixNoMatch
}

// denyFloorIndeterminate reports whether some deny-floor rule might apply to
// the request without the policy being able to prove it either way. Callers
// escalate rather than fall through: a deny floor that cannot be evaluated is
// not the same thing as a deny floor that does not match.
func (p *Policy) denyFloorIndeterminate(req Request) (Rule, bool) {
	for i := len(p.rules) - 1; i >= 0; i-- {
		rule := p.rules[i]
		if rule.DenyFloor && denyRuleOutcome(rule, req) == prefixIndeterminate {
			return rule, true
		}
	}
	return Rule{}, false
}

func orderedRuleOutcome(rule Rule, req Request) prefixOutcome {
	if rule.Remote.Origin != "" && rule.Remote != req.Remote {
		return prefixNoMatch
	}
	if !toolPatternMatches(rule.Tool, req) {
		return prefixNoMatch
	}
	if !rule.matchesCommand(req.Params) {
		return prefixNoMatch
	}
	if rule.Command != "" && rule.Decision == DecisionAllow && rule.Reason == "session rule" {
		var request struct {
			Background bool `json:"background"`
		}
		if json.Unmarshal(req.Params, &request) != nil || request.Background != rule.Background {
			return prefixNoMatch
		}
	}
	if len(rule.CommandPrefix) == 0 {
		return prefixMatch
	}
	command, ok := commandParam(req.Params)
	if !ok {
		return prefixNoMatch
	}
	if commandPrefixMatches(command, rule.CommandPrefix) {
		return prefixMatch
	}
	// An ask rule covers each command and uncertain invocations, like a deny.
	// Keep it in rule order so a later exact approval can still take effect.
	if rule.Decision == DecisionAsk {
		return commandPrefixOutcome(command, rule.CommandPrefix)
	}
	return prefixNoMatch
}

// A definite deny overrides all other rules. An uncertain deny takes
// precedence over grants, including later session approvals.
func denyRuleOutcome(rule Rule, req Request) prefixOutcome {
	if !toolPatternMatches(rule.Tool, req) {
		return prefixNoMatch
	}
	if !rule.matchesCommand(req.Params) {
		return prefixNoMatch
	}
	if len(rule.CommandPrefix) == 0 {
		return prefixMatch
	}
	command, ok := commandParam(req.Params)
	if !ok {
		return prefixNoMatch
	}
	return commandPrefixOutcome(command, rule.CommandPrefix)
}

func configProfile(name string, cfg config.PermissionConfig) (Profile, []Rule, error) {
	normalized := NormalizeProfile(Profile(name))
	if err := validateProfile(normalized); err == nil {
		return normalized, nil, nil
	}
	prof, ok := cfg.Profiles[name]
	if !ok {
		return "", nil, fmt.Errorf("unknown permission profile %q", name)
	}
	base := ProfileAsk
	var rules []Rule
	if raw := strings.TrimSpace(prof["default"]); raw != "" {
		decision := NormalizeDecision(Decision(raw))
		if !validDecision(decision) {
			return "", nil, fmt.Errorf("permissions.profiles.%s.default has invalid action %q", name, raw)
		}
		rules = append(rules, Rule{Tool: "*", Decision: decision, Reason: "profile " + name + " default"})
	}
	toolKeys := make([]string, 0, len(prof))
	for tool := range prof {
		if tool == "default" {
			continue
		}
		toolKeys = append(toolKeys, tool)
	}
	sortRuleKeys(toolKeys)
	for _, tool := range toolKeys {
		raw := prof[tool]
		decision := NormalizeDecision(Decision(raw))
		if !validDecision(decision) {
			return "", nil, fmt.Errorf("permissions.profiles.%s.%s has invalid action %q", name, tool, raw)
		}
		rules = append(rules, Rule{Tool: profileToolPattern(tool), Decision: decision, Reason: "profile " + name, DenyFloor: decision == DecisionDeny})
	}
	return base, rules, nil
}

func profileToolPattern(tool string) string {
	if tool == "mcp" {
		return "mcp:*"
	}
	return tool
}

func sortRuleKeys(keys []string) {
	sort.SliceStable(keys, func(i, j int) bool {
		left := profileToolPattern(keys[i])
		right := profileToolPattern(keys[j])
		if ls, rs := ruleSpecificity(left), ruleSpecificity(right); ls != rs {
			return ls < rs
		}
		return left < right
	})
}

func ruleSpecificity(pattern string) int {
	pattern = strings.TrimSpace(pattern)
	switch {
	case pattern == "" || pattern == "*":
		return 0
	case pattern == "mcp:*":
		return 1
	case strings.Contains(pattern, "*"):
		return 2
	default:
		return 3
	}
}

func profileDecision(profile Profile, req Request) (Decision, string) {
	switch profile {
	case ProfileSafe:
		if readOnlyTool(req.ToolName) {
			return DecisionAllow, "read-only tool"
		}
		return DecisionDeny, "safe profile denies non-read tools"
	case ProfileEdit:
		switch req.ToolName {
		case "write_file", "patch_file":
			return DecisionAllow, "edit profile allows file edits"
		case "execute_command":
			return DecisionAsk, "edit profile prompts for shell commands"
		}
		if readOnlyTool(req.ToolName) {
			return DecisionAllow, "read-only tool"
		}
		if req.RequiresApproval || req.isMCPTool() {
			return DecisionAsk, "edit profile prompts for approval-gated tools"
		}
		return DecisionAllow, "tool does not require approval"
	case ProfileAuto:
		switch req.ToolName {
		case "write_file", "patch_file", "execute_command":
			return DecisionAllow, "auto profile allows file edits and shell commands"
		}
		if readOnlyTool(req.ToolName) {
			return DecisionAllow, "read-only tool"
		}
		// Auto still prompts for the unusual, higher-risk surface — MCP
		// tools and anything a tool explicitly flags as approval-gated —
		// so it is a rung below full "bypass".
		if req.isMCPTool() {
			return DecisionAsk, "auto profile prompts for MCP tools"
		}
		if req.RequiresApproval {
			return DecisionAsk, "auto profile prompts for approval-gated tools"
		}
		return DecisionAllow, "tool does not require approval"
	case ProfileFull:
		return DecisionAllow, "full profile allows tools by default"
	case ProfileAsk:
		fallthrough
	default:
		if readOnlyTool(req.ToolName) {
			return DecisionAllow, "read-only tool"
		}
		if req.RequiresApproval || req.isMCPTool() {
			return DecisionAsk, "ask profile prompts for approval-gated tools"
		}
		return DecisionAllow, "tool does not require approval"
	}
}

func readOnlyTool(name string) bool {
	switch name {
	// "skill" belongs here because loading a body is retrieval, not action.
	// The steps a body suggests stay individually gated, which is the right
	// boundary: gating the read would train the user to approve reflexively
	// for something that cannot touch anything. Both fetch and web_search
	// reach the network, keeping them outside this list.
	case "read_file", "search_codebase", "list_directory", "list_symbols", "repo_map", "find_definition", "find_references", "get_diagnostics", "doctor", "collect_agent_results", "skill", "read_tool_output", "job_status", "job_output", "ask_user":
		return true
	default:
		return false
	}
}

func (req Request) isMCPTool() bool {
	return req.Remote.Origin != "" || strings.Contains(req.ToolName, "__")
}

func toolPatternMatches(pattern string, req Request) bool {
	name := req.ToolName
	pattern = strings.TrimSpace(pattern)
	switch {
	case pattern == "" || pattern == "*":
		return true
	case pattern == "mcp:*":
		return req.isMCPTool()
	case strings.HasPrefix(pattern, "mcp:"):
		return strings.TrimPrefix(pattern, "mcp:") == name
	default:
		first, tail, glob := strings.Cut(pattern, "*")
		if !glob {
			return pattern == name
		}
		rest, ok := strings.CutPrefix(name, first)
		if !ok {
			return false
		}
		for {
			part, next, more := strings.Cut(tail, "*")
			if !more {
				return strings.HasSuffix(rest, part)
			}
			_, after, matched := strings.Cut(rest, part)
			if !matched {
				return false
			}
			rest, tail = after, next
		}
	}
}

// ToolPatternMatches uses permission syntax for tool-scoped hook matchers.
func ToolPatternMatches(pattern, name string) bool {
	return toolPatternMatches(pattern, Request{ToolName: name})
}

// CommandPatternKind identifies a partial match without logging the pattern.
func (r Rule) CommandPatternKind() string {
	if r.commandRegex != nil {
		return "regex"
	}
	if r.CommandContains != "" {
		return "substring"
	}
	return ""
}

func (r Rule) matchesCommand(params json.RawMessage) bool {
	if r.Command == "" && r.CommandContains == "" && r.commandRegex == nil {
		return true
	}
	command, ok := commandParam(params)
	if !ok {
		return false
	}
	switch {
	case r.commandRegex != nil:
		return r.commandRegex.MatchString(command)
	case r.CommandContains != "":
		return strings.Contains(command, r.CommandContains)
	default:
		return command == r.Command
	}
}

// Only a command prefix can yield an indeterminate rule match.
type prefixOutcome int

const (
	prefixNoMatch prefixOutcome = iota
	prefixMatch
	prefixIndeterminate
)

// shellControlChars separate one simple command from another inside a single
// command string. Splitting on them lets a deny rule see each stage of a
// pipeline, each side of `&&`, and the body of a `$(...)` substitution.
const shellControlChars = ";&|<>()`\n\r"

// commandIndirection lists commands that take another command as an argument.
// A deny rule cannot see through them from the command string alone, so their
// presence makes the outcome indeterminate rather than a clean miss.
var commandIndirection = map[string]bool{
	"bash": true, "command": true, "dash": true, "doas": true, "env": true,
	"eval": true, "exec": true, "fish": true, "ksh": true, "nice": true,
	"nohup": true, "sh": true, "ssh": true, "sudo": true, "timeout": true,
	"watch": true, "xargs": true, "zsh": true,
	// Scripting interpreters and Windows shells take a program as an
	// argument just as `sh -c` does; `python -c "import os; os.system('git
	// push')"` is the same indirection with different spelling.
	"python": true, "python3": true, "perl": true, "ruby": true, "node": true,
	"deno": true, "bun": true, "php": true, "pwsh": true, "powershell": true,
	"cmd": true, "busybox": true, "su": true, "runuser": true, "chroot": true,
	"setsid": true, "stdbuf": true, "time": true, "strace": true,
	// Shell builtins and control-flow words can introduce another command
	// without a separator that splitSimpleCommands recognises.
	"call": true, "start": true, "if": true, "then": true, "else": true,
	"elif": true, "for": true, "while": true, "until": true, "do": true,
	"case": true,
}

// quoteChars are the characters a shell uses to build a word out of pieces.
// `"git" push` and `gi""t push` are both `git push` once the shell has
// unquoted them, so a deny comparison has to see through the quotes.
const quoteChars = `"'`

// unquoteField strips shell quote characters from one word. It is not a full
// unquoting -- it does not interpret escapes or expansions -- which is why
// the caller treats a word that still carries a backslash, `$`, or backtick
// as unresolvable rather than as a clean miss.
func unquoteField(field string) string {
	if !strings.ContainsAny(field, quoteChars) {
		return field
	}
	var b strings.Builder
	for _, r := range field {
		if r == '"' || r == '\'' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// fieldUnresolvable reports whether a word could still change meaning after
// the unquoting above: an escape, a variable, or a substitution.
func fieldUnresolvable(field string) bool {
	return strings.ContainsAny(field, "\\$`%^!*?[")
}

// A Windows host can target a POSIX SSH backend. Check executable aliases
// in both languages for restrictions and keep grants case-sensitive.
func normalizedExecutableName(name string) string {
	name = strings.ToLower(name)
	for _, suffix := range []string{".exe", ".com", ".cmd", ".bat"} {
		if strings.HasSuffix(name, suffix) {
			return strings.TrimSuffix(name, suffix)
		}
	}
	return name
}

// wordAppearsLater reports whether any of the words, unquoted, equals want,
// or is unresolvable and so might.
func wordAppearsLater(fields []string, want string) bool {
	for _, field := range fields {
		got := unquoteField(field)
		if strings.EqualFold(got, want) || fieldUnresolvable(got) {
			return true
		}
	}
	return false
}

// prefixOutcomeForFields compares one simple command against a prefix. It
// sees through quoting, and it does not let an option between the prefix
// words turn a match into a miss: `git -C . push` is a `git push` as far as a
// deny rule is concerned, but the policy cannot know from the string alone
// whether `-C` consumed `.` or `push`, so it says "indeterminate" rather than
// either "denied" or "not denied".
func prefixOutcomeForFields(fields, prefix []string) prefixOutcome {
	if len(fields) == 0 || len(prefix) == 0 {
		return prefixNoMatch
	}
	head := unquoteField(fields[0])
	if normalizedExecutableName(head) != normalizedExecutableName(prefix[0]) {
		if fieldUnresolvable(head) {
			// `\git push` or `$GIT push`: the first word is not knowable.
			return prefixIndeterminate
		}
		return prefixNoMatch
	}
	if fieldUnresolvable(fields[0]) {
		return prefixIndeterminate
	}
	skippedOption := false
	i := 1
	for _, want := range prefix[1:] {
		// A flag can itself be part of the deny prefix (for example rm -rf).
		// Do not skip the very token the rule is trying to prohibit.
		for i < len(fields) && strings.HasPrefix(fields[i], "-") && !strings.EqualFold(unquoteField(fields[i]), want) {
			skippedOption = true
			i++
		}
		if i >= len(fields) {
			// Ran out of words: the prefix word is provably absent.
			return prefixNoMatch
		}
		got := unquoteField(fields[i])
		if !strings.EqualFold(got, want) {
			if fieldUnresolvable(got) {
				return prefixIndeterminate
			}
			if skippedOption && wordAppearsLater(fields[i:], want) {
				// `git -C . push`: whether `-C` consumed `.` cannot be known
				// from the string, and the denied word is still ahead.
				return prefixIndeterminate
			}
			// `git -C . status`: no option arity could make this a push.
			return prefixNoMatch
		}
		if fieldUnresolvable(fields[i]) {
			return prefixIndeterminate
		}
		i++
	}
	return prefixMatch
}

// commandPrefixOutcome checks each stage for ask and deny rules. A definite
// match anywhere takes precedence over uncertainty in another stage.
func commandPrefixOutcome(command string, prefix []string) prefixOutcome {
	// Expansions can introduce whole commands, not just change the word in
	// which they occur: cmd.exe reparses '&' supplied by %VARIABLE%. POSIX
	// globbing can likewise turn `git p*` into `git push`. We cannot resolve
	// either from the request, including when they occur in an unrelated word.
	indeterminate := strings.ContainsAny(command, "%^!*?[")
	for _, segment := range splitSimpleCommands(command) {
		fields := segment.fields
		if segment.redirectTarget && len(fields) > 0 {
			// The word after `>` or `<` names a file, not a command.
			fields = fields[1:]
		}
		fields = stripEnvAssignments(fields)
		if len(fields) == 0 {
			continue
		}
		switch prefixOutcomeForFields(fields, prefix) {
		case prefixMatch:
			return prefixMatch
		case prefixIndeterminate:
			indeterminate = true
		}
		head := unquoteField(strings.TrimPrefix(fields[0], "$"))
		if commandIndirection[normalizedExecutableName(head)] || isScriptPath(head) {
			indeterminate = true
		}
	}
	if indeterminate {
		return prefixIndeterminate
	}
	return prefixNoMatch
}

// commandSegment is one simple command carved out of a larger command string,
// along with whether it followed a redirection operator.
type commandSegment struct {
	fields         []string
	redirectTarget bool
}

// splitSimpleCommands breaks a command string on shell control operators so
// each stage can be evaluated on its own. It is deliberately not a shell
// parser: it over-approximates, which is the safe direction for a deny rule.
func splitSimpleCommands(command string) []commandSegment {
	var (
		out      []commandSegment
		current  strings.Builder
		redirect bool
	)
	flush := func(nextRedirect bool) {
		text := strings.TrimSpace(current.String())
		current.Reset()
		if text != "" {
			out = append(out, commandSegment{fields: strings.Fields(text), redirectTarget: redirect})
		}
		redirect = nextRedirect
	}
	for _, r := range command {
		if strings.ContainsRune(shellControlChars, r) {
			flush(r == '<' || r == '>')
			continue
		}
		current.WriteRune(r)
	}
	flush(false)
	return out
}

// isScriptPath reports whether a word names a file rather than a bare command.
// A deny rule cannot see what `./deploy.sh` runs, so invoking a script is the
// same class of indirection as invoking an interpreter.
func isScriptPath(field string) bool {
	lower := strings.ToLower(field)
	return strings.ContainsAny(field, "/\\") || strings.HasSuffix(lower, ".bat") || strings.HasSuffix(lower, ".cmd")
}

// stripEnvAssignments drops leading NAME=value words so `FOO=bar git push`
// is still recognised as a `git push` invocation.
func stripEnvAssignments(fields []string) []string {
	for len(fields) > 0 {
		name, _, ok := strings.Cut(fields[0], "=")
		if !ok || name == "" || strings.ContainsAny(name, "/\\.") {
			break
		}
		fields = fields[1:]
	}
	return fields
}

func commandPrefixMatches(command string, prefix []string) bool {
	// A prefix rule describes one simple command invocation. Never let it
	// authorize a larger shell program assembled with control operators,
	// redirections, substitutions, or newlines. Exact command rules remain
	// available when a user deliberately approves such a program verbatim.
	if strings.ContainsAny(command, ";&|<>`$()\n\r%^!") {
		return false
	}
	fields := strings.Fields(command)
	if len(fields) < len(prefix) {
		return false
	}
	for i, want := range prefix {
		if fields[i] != want {
			return false
		}
	}
	return true
}

func commandParam(params json.RawMessage) (string, bool) {
	var obj struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(params, &obj); err != nil {
		return "", false
	}
	return obj.Command, strings.TrimSpace(obj.Command) != ""
}

func ParseProfile(raw string) (Profile, error) {
	profile := NormalizeProfile(Profile(raw))
	if err := validateProfile(profile); err != nil {
		return "", err
	}
	return profile, nil
}

func ParseAction(raw string) (Decision, error) {
	decision := NormalizeDecision(Decision(raw))
	if !validDecision(decision) {
		return "", fmt.Errorf("unknown permission action %q", raw)
	}
	return decision, nil
}

func NormalizeProfile(profile Profile) Profile {
	switch strings.ToLower(strings.TrimSpace(string(profile))) {
	case "", "balanced", "ask":
		return ProfileAsk
	case "read_only", "read-only", "readonly", "safe":
		return ProfileSafe
	case "edit", "accept_edits", "accept-edits", "workspace-write", "workspace_write":
		return ProfileEdit
	case "auto", "auto_accept", "auto-accept", "automatic":
		return ProfileAuto
	case "trusted", "trust", "bypass", "full", "bypass_permissions":
		return ProfileFull
	default:
		return Profile(strings.ToLower(strings.TrimSpace(string(profile))))
	}
}

func NormalizeDecision(decision Decision) Decision {
	return Decision(strings.ToLower(strings.TrimSpace(string(decision))))
}

func validateProfile(profile Profile) error {
	switch profile {
	case ProfileSafe, ProfileAsk, ProfileEdit, ProfileAuto, ProfileFull:
		return nil
	default:
		return fmt.Errorf("unknown permission profile %q", profile)
	}
}

func validDecision(decision Decision) bool {
	switch decision {
	case DecisionAllow, DecisionAsk, DecisionDeny:
		return true
	default:
		return false
	}
}

func Profiles() []Profile {
	return []Profile{ProfileSafe, ProfileAsk, ProfileEdit, ProfileAuto, ProfileFull}
}

func ProfileConfigName(profile Profile) string {
	switch NormalizeProfile(profile) {
	case ProfileSafe:
		return "read_only"
	case ProfileAsk:
		return "ask"
	case ProfileEdit:
		return "accept_edits"
	case ProfileAuto:
		return "auto"
	case ProfileFull:
		return "bypass"
	default:
		return string(profile)
	}
}

func ProfileSummary(profile Profile) string {
	switch NormalizeProfile(profile) {
	case ProfileSafe:
		return "read/search/list auto; edits, shell, MCP, and agents denied"
	case ProfileAsk:
		return "read/search/list auto; edits, shell, MCP, and agents prompt"
	case ProfileEdit:
		return "file edits auto; shell, MCP, and agents prompt"
	case ProfileAuto:
		return "file edits and shell auto; MCP and approval-gated tools prompt"
	case ProfileFull:
		return "tools auto-approve subject to rules and remote MCP consent"
	default:
		return "unknown profile"
	}
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// ForFork keeps configured rules and restrictive user decisions while
// dropping session-only approvals and bypass mode in the new conversation.
func (p *Policy) ForFork() *Policy {
	next := &Policy{profile: ProfileAsk}
	if p.Profile() == ProfileSafe {
		next.profile = ProfileSafe
	}
	for _, r := range p.Rules() {
		if r.Reason == "session rule" && r.Decision == DecisionAllow {
			continue
		}
		next.rules = append(next.rules, r)
	}
	return next
}
