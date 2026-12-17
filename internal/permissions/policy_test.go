package permissions

import (
	"encoding/json"
	"testing"

	"github.com/packetcode/packetcode/internal/config"
)

func TestRemoteMCPDenyUsesDestinationEvenWithoutAliasSeparator(t *testing.T) {
	target := RemoteTarget{Server: "_", Origin: "https://example.org:443", Name: "read_file"}
	req := Request{ToolName: "read_file", Remote: target}
	p := DefaultPolicy().WithProfile(ProfileFull)
	assertDecision(t, p, req, DecisionAsk)
	assertDecision(t, p.WithRemoteApproval(req.ToolName, target), req, DecisionAllow)
	assertDecision(t, p.WithProfile(ProfileSafe), req, DecisionDeny)
	blocked := p.WithRule("mcp:*", DecisionDeny).WithRemoteApproval(req.ToolName, target)
	assertDecision(t, blocked, req, DecisionDeny)
	assertDecision(t, blocked, Request{ToolName: "read_file"}, DecisionAllow)
}

func TestPolicy_DefaultProfilePromptsDestructiveAllowsRead(t *testing.T) {
	p := Must(config.PermissionConfig{})

	assertDecision(t, p, Request{ToolName: "read_file"}, DecisionAllow)
	assertDecision(t, p, Request{ToolName: "list_symbols"}, DecisionAllow)
	assertDecision(t, p, Request{ToolName: "find_definition"}, DecisionAllow)
	assertDecision(t, p, Request{ToolName: "find_references"}, DecisionAllow)
	assertDecision(t, p, Request{ToolName: "get_diagnostics"}, DecisionAllow)
	assertDecision(t, p, Request{ToolName: "collect_agent_results", RequiresApproval: true}, DecisionAllow)
	assertDecision(t, p, Request{ToolName: "write_file", RequiresApproval: true}, DecisionAsk)
	assertDecision(t, p, Request{ToolName: "execute_command", RequiresApproval: true}, DecisionAsk)
	assertDecision(t, p, Request{ToolName: "filesystem__write_file", RequiresApproval: true}, DecisionAsk)
}

func TestPolicy_FullProfileAllowsAllExceptExplicitDeny(t *testing.T) {
	p := Must(config.PermissionConfig{
		Profile: string(ProfileFull),
		Rules: []config.PermissionRule{{
			Tool:   "execute_command",
			Action: string(DecisionDeny),
			Reason: "shell disabled",
		}},
	})

	assertDecision(t, p, Request{ToolName: "write_file", RequiresApproval: true}, DecisionAllow)
	res := p.Decide(Request{ToolName: "execute_command", RequiresApproval: true})
	if res.Decision != DecisionDeny || res.Reason != "shell disabled" {
		t.Fatalf("deny rule = %+v", res)
	}
}

func TestPolicy_SafeProfileDeniesDestructiveAndAllowsRead(t *testing.T) {
	p := Must(config.PermissionConfig{Profile: string(ProfileSafe)})

	assertDecision(t, p, Request{ToolName: "search_codebase"}, DecisionAllow)
	assertDecision(t, p, Request{ToolName: "find_references"}, DecisionAllow)
	assertDecision(t, p, Request{ToolName: "get_diagnostics"}, DecisionAllow)
	assertDecision(t, p, Request{ToolName: "collect_agent_results", RequiresApproval: true}, DecisionAllow)
	assertDecision(t, p, Request{ToolName: "patch_file", RequiresApproval: true}, DecisionDeny)
	assertDecision(t, p, Request{ToolName: "spawn_agent", RequiresApproval: true}, DecisionDeny)
	assertDecision(t, p, Request{ToolName: "filesystem__read_file", RequiresApproval: true}, DecisionDeny)
}

func TestPolicy_RuleSpecificityAndOrder(t *testing.T) {
	p := Must(config.PermissionConfig{
		Profile: string(ProfileAsk),
		Rules: []config.PermissionRule{
			{Tool: "mcp:*", Action: string(DecisionAsk)},
			{Tool: "filesystem__read_file", Action: string(DecisionAllow)},
		},
	})

	assertDecision(t, p, Request{ToolName: "filesystem__read_file", RequiresApproval: true}, DecisionAllow)
	assertDecision(t, p, Request{ToolName: "filesystem__write_file", RequiresApproval: true}, DecisionAsk)
}

func TestPolicy_CommandPrefixMatchesFields(t *testing.T) {
	for _, profile := range []string{"auto", "bypass", "custom"} {
		t.Run(profile, func(t *testing.T) {
			p := Must(config.PermissionConfig{
				Profile: profile,
				Profiles: map[string]config.PermissionProfile{
					"custom": {"execute_command": "allow"},
				},
				Rules: []config.PermissionRule{{
					Tool:          "execute_command",
					Action:        "ask",
					CommandPrefix: []string{"git", "status"},
				}},
			})
			for _, command := range []string{
				"git status --short",
				"git status; :",
				"git status && echo chained",
				"false || git status",
				"echo start; git status --short",
				"git status | sh",
				"cat notes | git status",
				"git status > /tmp/result",
				"git status $(other)",
				"echo $(git status)",
				"git status\necho chained",
				"echo start\r\ngit status",
				`FOO=bar "git" status`,
				"GIT.EXE STATUS",
				"git --no-pager status",
				"git -C . status",
				"git $VERB",
				"echo %PAYLOAD%",
				"sh -c 'git status'",
				"cmd /c git status",
				"./review.sh",
			} {
				assertCommandDecision(t, p, command, DecisionAsk)
			}
			for _, command := range []string{
				"git status-rm",
				"git -C . diff",
				"git diff && git log",
				"ls -la | wc -l",
				`echo "git status"`,
				"cat notes.txt > /tmp/result",
			} {
				assertCommandDecision(t, p, command, DecisionAllow)
			}
		})
	}
}

// A deny floor must hold against a command that merely wraps the denied
// invocation. Allow-direction prefix matching refuses to match anything but a
// simple command; reusing that refusal on a deny rule turned "cannot prove it
// matches" into "does not match", so every command below used to fall through
// to the auto profile and run.
func TestPolicy_DenyFloorHoldsAcrossCompoundCommands(t *testing.T) {
	p := denyPushPolicy()

	for _, command := range []string{
		"git push origin main",
		"git push origin main; :",
		"true && git push origin main",
		"echo start; git push origin main",
		"ls | git push origin main",
		"echo $(git push origin main)",
		"GIT_SSH_COMMAND=ssh git push origin main",
		"git push origin main\necho done",
	} {
		assertCommandDecision(t, p, command, DecisionDeny)
	}
}

// Indirection through an interpreter or a script cannot be resolved from the
// command string, so the policy escalates to an approval prompt instead of
// answering "not denied".
func TestPolicy_DenyFloorEscalatesUnprovableIndirection(t *testing.T) {
	p := denyPushPolicy()

	for _, command := range []string{
		"sh -c 'git push origin main'",
		"bash -lc \"git push origin main\"",
		"env FOO=bar sh -c 'git push'",
		"xargs git",
		"./deploy.sh",
		"scripts/release.sh --force",
	} {
		assertCommandDecision(t, p, command, DecisionAsk)
	}
}

// Escalation must not become noise: a compound command that provably has
// nothing to do with the deny rule still runs without a prompt.
func TestPolicy_DenyFloorLeavesUnrelatedCommandsAlone(t *testing.T) {
	p := denyPushPolicy()

	for _, command := range []string{
		"ls -la | wc -l",
		"echo one && echo two",
		"git status --short",
		"git pushed-branch-report",
		"cat notes.txt > /tmp/out",
	} {
		assertCommandDecision(t, p, command, DecisionAllow)
	}
}

// Escalation only ever tightens. A profile that already asks or denies is not
// loosened by an indeterminate deny floor.
func TestPolicy_DenyFloorEscalationNeverWeakens(t *testing.T) {
	ask := Must(config.PermissionConfig{
		Profile: string(ProfileAsk),
		Rules: []config.PermissionRule{{
			Tool:          "execute_command",
			Action:        string(DecisionDeny),
			CommandPrefix: []string{"git", "push"},
		}},
	})
	assertCommandDecision(t, ask, "sh -c 'ls'", DecisionAsk)

	tool := Must(config.PermissionConfig{
		Profile: string(ProfileAuto),
		Rules: []config.PermissionRule{{
			Tool:   "execute_command",
			Action: string(DecisionDeny),
			Reason: "shell disabled",
		}},
	})
	assertCommandDecision(t, tool, "sh -c 'anything'", DecisionDeny)
}

func denyPushPolicy() *Policy {
	return Must(config.PermissionConfig{
		Profile: string(ProfileAuto),
		Rules: []config.PermissionRule{{
			Tool:          "execute_command",
			Action:        string(DecisionDeny),
			CommandPrefix: []string{"git", "push"},
			Reason:        "no pushes",
		}},
	})
}

func assertCommandDecision(t *testing.T, p *Policy, command string, want Decision) {
	t.Helper()
	params, err := json.Marshal(map[string]any{"command": command})
	if err != nil {
		t.Fatalf("marshal command %q: %v", command, err)
	}
	got := p.Decide(Request{ToolName: "execute_command", RequiresApproval: true, Params: params})
	if got.Decision != want {
		t.Fatalf("Decide(%q) = %s (%s), want %s", command, got.Decision, got.Reason, want)
	}
}

func TestPolicy_SafeProfileIsNonReadOnlySafetyFloor(t *testing.T) {
	p := Must(config.PermissionConfig{
		Profile: string(ProfileSafe),
		Rules: []config.PermissionRule{
			{Tool: "execute_command", Action: string(DecisionAllow)},
			{Tool: "mcp:*", Action: string(DecisionAsk)},
		},
	}).WithRule("write_file", DecisionAllow)

	for _, tool := range []string{"execute_command", "write_file", "filesystem__read_file"} {
		assertDecision(t, p, Request{ToolName: tool, RequiresApproval: true}, DecisionDeny)
	}
}

func TestPolicy_ConfiguredDenyIsFloorForLaterSessionAllow(t *testing.T) {
	p := Must(config.PermissionConfig{
		Profile: string(ProfileFull),
		Rules: []config.PermissionRule{{
			Tool:   "execute_command",
			Action: string(DecisionDeny),
		}},
	}).WithRule("execute_command", DecisionAllow)

	assertDecision(t, p, Request{ToolName: "execute_command", RequiresApproval: true}, DecisionDeny)
}

func TestPolicy_EmptySessionCommandRulesAreNoOps(t *testing.T) {
	p := Must(config.PermissionConfig{Profile: string(ProfileSafe)})
	p = p.WithCommandRule("", DecisionAllow)
	p = p.WithCommandPrefixRule(nil, DecisionAllow)
	params, _ := json.Marshal(map[string]any{"command": "echo harmless"})
	assertDecision(t, p, Request{ToolName: "execute_command", RequiresApproval: true, Params: params}, DecisionDeny)
}

func TestPolicy_CustomProfileAndRules(t *testing.T) {
	p := Must(config.PermissionConfig{
		Profile: "balanced-plus",
		Profiles: map[string]config.PermissionProfile{
			"balanced-plus": {
				"default":         "ask",
				"read_file":       "allow",
				"search_codebase": "allow",
				"list_directory":  "allow",
				"mcp":             "ask",
			},
		},
		Rules: []config.PermissionRule{{
			Tool:    "execute_command",
			Action:  "deny",
			Command: "rm -rf *",
			Reason:  "destructive delete",
		}},
	})

	assertDecision(t, p, Request{ToolName: "read_file"}, DecisionAllow)
	assertDecision(t, p, Request{ToolName: "filesystem__read_file", RequiresApproval: true}, DecisionAsk)
	params, _ := json.Marshal(map[string]any{"command": "rm -rf *"})
	res := p.Decide(Request{ToolName: "execute_command", RequiresApproval: true, Params: params})
	if res.Decision != DecisionDeny || res.Reason != "destructive delete" {
		t.Fatalf("exact command deny = %+v", res)
	}
}

func TestPolicy_CustomProfileDefaultDenyIsTrueFallback(t *testing.T) {
	p := Must(config.PermissionConfig{
		Profile: "locked",
		Profiles: map[string]config.PermissionProfile{
			"locked": {
				"default":   "deny",
				"read_file": "allow",
			},
		},
	})

	assertDecision(t, p, Request{ToolName: "read_file"}, DecisionAllow)
	assertDecision(t, p, Request{ToolName: "search_codebase"}, DecisionDeny)
	assertDecision(t, p, Request{ToolName: "execute_command", RequiresApproval: true}, DecisionDeny)
}

func TestPolicy_MapBackedRulesAreDeterministicAndSpecificWins(t *testing.T) {
	cfg := config.PermissionConfig{
		Profile: "custom",
		Profiles: map[string]config.PermissionProfile{
			"custom": {
				"default":          "ask",
				"mcp":              "allow",
				"server__danger":   "deny",
				"filesystem__safe": "allow",
			},
		},
		Tools: map[string]string{
			"filesystem__*":      "allow",
			"filesystem__danger": "deny",
		},
	}
	for i := 0; i < 50; i++ {
		p := Must(cfg)
		assertDecision(t, p, Request{ToolName: "filesystem__read_file", RequiresApproval: true}, DecisionAllow)
		assertDecision(t, p, Request{ToolName: "filesystem__danger", RequiresApproval: true}, DecisionDeny)
		assertDecision(t, p, Request{ToolName: "server__read", RequiresApproval: true}, DecisionAllow)
		assertDecision(t, p, Request{ToolName: "server__danger", RequiresApproval: true}, DecisionDeny)
	}
}

func assertDecision(t *testing.T, p *Policy, req Request, want Decision) {
	t.Helper()
	if got := p.Decide(req); got.Decision != want {
		t.Fatalf("Decide(%+v) = %+v, want %s", req, got, want)
	}
}

// A session or skill allow for execute_command must not switch the deny
// floor off. The floor could not prove that `sh -c 'git push'` is not a push,
// and an allow rule does not make it any more knowable.
func TestPolicy_AllowRuleDoesNotDisableDenyFloorEscalation(t *testing.T) {
	for name, p := range map[string]*Policy{
		"tool allow":   denyPushPolicy().WithRule("execute_command", DecisionAllow),
		"prefix allow": denyPushPolicy().WithCommandPrefixRule([]string{"sh"}, DecisionAllow),
	} {
		t.Run(name, func(t *testing.T) {
			assertCommandDecision(t, p, "sh -c 'git push origin main'", DecisionAsk)
			assertCommandDecision(t, p, "git push origin main", DecisionDeny)
			assertCommandDecision(t, p, "git status", DecisionAllow)
		})
	}
}

// Quoting is how a shell spells a word, not a different word. A deny prefix
// has to see `"git" push` as `git push`, and anything it cannot resolve --
// an escape, a variable, an option between the prefix words -- as a reason
// to ask rather than a reason to allow.
func TestPolicy_DenyFloorSeesThroughQuotingAndOptions(t *testing.T) {
	p := denyPushPolicy()

	for _, command := range []string{
		`"git" push origin main`,
		`git "push" origin main`,
		`'git' push`,
		`gi""t push`,
		`git --no-pager push`,
	} {
		assertCommandDecision(t, p, command, DecisionDeny)
	}
	for _, command := range []string{
		`git -C . push`,
		`git -c core.x=y push`,
		`\git push`,
		`$GIT push`,
		`git $VERB origin`,
		`pwsh -Command "git push"`,
		`cmd /c git push`,
	} {
		assertCommandDecision(t, p, command, DecisionAsk)
	}
	// Escalation is monotonic, so an interpreter invocation that also exposes
	// the denied words through quoting may land on deny rather than ask. What
	// it must never do is run.
	for _, command := range []string{
		`python -c "import os; os.system('git push')"`,
		`node -e "require('child_process').execSync('git push')"`,
	} {
		params, _ := json.Marshal(map[string]any{"command": command})
		got := p.Decide(Request{ToolName: "execute_command", RequiresApproval: true, Params: params})
		if got.Decision == DecisionAllow {
			t.Fatalf("Decide(%q) allowed an interpreter that may push", command)
		}
	}
	for _, command := range []string{
		`git status --short`,
		`git -C . status`,
		`echo "git push"`,
	} {
		assertCommandDecision(t, p, command, DecisionAllow)
	}
}
