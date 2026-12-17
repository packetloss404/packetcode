package permissions

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/packetcode/packetcode/internal/config"
)

func TestPolicy_AskPrefixKeepsRuleOrderAndDenyFloors(t *testing.T) {
	const compound = "git status && git push"
	const indirect = "sh -c 'git status'"
	prefix := []string{"git", "status"}
	ask := DefaultPolicy().WithProfile(ProfileFull).
		WithRule("execute_command", DecisionAllow).
		WithCommandPrefixRule(prefix, DecisionAsk)
	deny := ask.WithCommandPrefixRule([]string{"git", "push"}, DecisionDeny)
	for _, command := range []string{compound, indirect} {
		assertCommandDecision(t, ask, command, DecisionAsk)
		assertCommandDecision(t, ask.WithCommandRule(command, DecisionAllow), command, DecisionAllow)
		assertCommandDecision(t, ask.WithShellRule(command, DecisionAllow, true), command, DecisionAsk)
		assertCommandDecision(t, ask.WithProfile(ProfileSafe), command, DecisionDeny)
	}
	assertCommandDecision(t, deny.WithCommandPrefixRule(prefix, DecisionAsk), compound, DecisionDeny)
	assertCommandDecision(t, deny.WithCommandRule(compound, DecisionAllow), compound, DecisionDeny)
	assertCommandDecision(t, deny.WithCommandRule(indirect, DecisionAllow), indirect, DecisionAsk)

	// Only an exact grant can remember a compound shell program by text.
	allow := DefaultPolicy().WithCommandPrefixRule(prefix, DecisionAllow)
	assertCommandDecision(t, allow, "git status --short", DecisionAllow)
	for _, command := range []string{compound, "git status | cat", "echo $(git status)", "GIT.EXE STATUS"} {
		assertCommandDecision(t, allow, command, DecisionAsk)
	}
}

func TestPolicy_AskPrefixExplainsMatchesAndUncertainty(t *testing.T) {
	const reason = "review status checks"
	p := Must(config.PermissionConfig{
		Profile: "auto",
		Rules: []config.PermissionRule{{
			Tool: "execute_command", CommandPrefix: []string{"git", "status"}, Action: "ask", Reason: reason,
		}},
	})
	for _, tc := range []struct {
		command   string
		uncertain bool
	}{
		{"echo private-value && git status", false},
		{"echo private-value && git $VERB", true},
		{"sh -c 'echo private-value' && git status", false},
	} {
		params, err := json.Marshal(map[string]any{"command": tc.command, "background": true})
		if err != nil {
			t.Fatal(err)
		}
		got := p.Decide(Request{ToolName: "execute_command", RequiresApproval: true, Params: params})
		if got.Decision != DecisionAsk || got.Rule == nil || got.Rule.DenyFloor || got.Rule.Reason != reason ||
			!strings.Contains(got.Reason, reason) || strings.Contains(got.Reason, "private-value") ||
			strings.Contains(got.Reason, "may apply") != tc.uncertain {
			t.Fatalf("Decide(%q) = %+v, rule = %+v", tc.command, got, got.Rule)
		}
		assertDecision(t, p, Request{ToolName: "read_file", Params: params}, DecisionAllow)
	}
	assertDecision(t, p, Request{ToolName: "execute_command", RequiresApproval: true}, DecisionAllow)
}

// Policies also run against SSH backends, so both command languages must be
// handled regardless of which platform executes this test.
func TestPolicy_DenyPrefixCoversWindowsAliases(t *testing.T) {
	p := denyPushPolicy().WithRule("execute_command", DecisionAllow)
	for _, command := range []string{
		"GIT push origin main",
		"git.exe push origin main",
		"Git.EXE push origin main",
		"git PUSH origin main",
	} {
		t.Run(command, func(t *testing.T) {
			assertCommandDecision(t, p, command, DecisionDeny)
		})
	}
}

func TestPolicy_DenyPrefixEscalatesShellExpansionAndIndirection(t *testing.T) {
	p := denyPushPolicy().WithRule("execute_command", DecisionAllow)
	for _, command := range []string{
		"gi^t push origin main",
		"git %VERB% origin main",
		"echo %PAYLOAD%",
		"echo !PAYLOAD!",
		"git p* origin main",
		"g?t push origin main",
		"git p[us][sh]h origin main",
		"PoWeRsHeLl.EXE -Command Write-Output harmless",
		"CMD.EXE /c echo harmless",
		"call git push origin main",
		"start git push origin main",
		"if exist marker git push origin main",
		"if true; then git push origin main; fi",
		"release.cmd",
		"release.BAT",
	} {
		t.Run(command, func(t *testing.T) {
			assertCommandDecision(t, p, command, DecisionAsk)
		})
	}
}

func TestPolicy_ScopedAllowRefusesCMDExpansion(t *testing.T) {
	p := DefaultPolicy().WithCommandPrefixRule([]string{"echo"}, DecisionAllow)
	for _, command := range []string{
		"echo %PAYLOAD%",
		"echo !PAYLOAD!",
		"echo escaped^word",
	} {
		t.Run(command, func(t *testing.T) {
			assertCommandDecision(t, p, command, DecisionAsk)
		})
	}
	assertCommandDecision(t, p, "echo ordinary arguments", DecisionAllow)
	assertCommandDecision(t, p, "ECHO ordinary arguments", DecisionAsk)
	// Deliberately remembered complete programs retain byte-for-byte rules.
	assertCommandDecision(t, p.WithCommandRule("echo %PAYLOAD%", DecisionAllow), "echo %PAYLOAD%", DecisionAllow)
}

func TestPolicy_DenyPrefixRetainsExplicitOptionTokens(t *testing.T) {
	p := DefaultPolicy().WithProfile(ProfileAuto).
		WithCommandPrefixRule([]string{"rm", "-rf"}, DecisionDeny).
		WithRule("execute_command", DecisionAllow)
	for _, command := range []string{
		"rm -rf target",
		"rm -rf target && echo done",
		"echo start; rm -rf target",
		`rm "-rf" target`,
	} {
		t.Run(command, func(t *testing.T) {
			assertCommandDecision(t, p, command, DecisionDeny)
		})
	}
	assertCommandDecision(t, p, "rm harmless.txt", DecisionAllow)
}
