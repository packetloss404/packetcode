package permissions

import (
	"strings"
	"testing"

	"github.com/packetcode/packetcode/internal/config"
)

func TestCommandPatternsRespectDenyFloor(t *testing.T) {
	p := Must(config.PermissionConfig{Profile: "auto", Rules: []config.PermissionRule{
		{Tool: "execute_command", Action: "ask", CommandContains: "--force"},
		{Tool: "execute_command", Action: "deny", CommandRegex: `(?i)git\s+push\b`},
	}})
	assertCommandDecision(t, p, "git branch --force main", DecisionAsk)
	assertCommandDecision(t, p, "git status", DecisionAllow)
	cmd := "echo ok && GIT  PUSH --force"
	assertCommandDecision(t, p.WithCommandRule(cmd, DecisionAllow).WithProfile(ProfileFull), cmd, DecisionDeny)
	if strings.Contains(strings.Join(p.SummaryLines(), " "), "--force") {
		t.Fatal("command pattern printed")
	}
	if !p.KeepsLimits(p.WithProfile(ProfileAsk).WithProfile(ProfileAuto)) {
		t.Fatal("equivalent rules must keep the limits")
	}
}

func TestInvalidCommandPatterns(t *testing.T) {
	for _, bad := range []config.PermissionRule{
		{Tool: "read_file", Action: "deny", CommandContains: "txt"},
		{Tool: "execute_command", Action: "allow", CommandRegex: "ok"},
		{Tool: "execute_command", Action: "allow", CommandContains: "ok"},
		{Tool: "execute_command", Action: "deny", CommandRegex: "["},
		{Tool: "execute_command", Action: "deny", CommandContains: "push", CommandPrefix: []string{"git"}},
		{Tool: "execute_command", Action: "deny", CommandContains: "push", CommandRegex: "git"},
	} {
		if _, err := New(config.PermissionConfig{Rules: []config.PermissionRule{bad}}); err == nil {
			t.Errorf("accepted %#v", bad)
		}
	}
}

func TestGlobDenySurvivesLaterAllow(t *testing.T) {
	p := DefaultPolicy().WithRule("*_file", DecisionDeny).WithRule("write_file", DecisionAllow)
	assertDecision(t, p, Request{ToolName: "write_file"}, DecisionDeny)
}
