package permissions

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/packetcode/packetcode/internal/config"
)

func TestCommandPatternsRespectDenyFloor(t *testing.T) {
	p := Must(config.PermissionConfig{Profile: "auto", Rules: []config.PermissionRule{
		{Tool: "execute_command", Action: "ask", CommandContains: new("--force")},
		{Tool: "execute_command", Action: "deny", CommandRegex: new(`(?i)git\s+push\b`)},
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
		{Tool: "read_file", Action: "deny", CommandContains: new("txt")},
		{Tool: "execute_command", Action: "allow", CommandRegex: new("ok")},
		{Tool: "execute_command", Action: "allow", CommandContains: new("ok")},
		{Tool: "execute_command", Action: "deny", CommandRegex: new("[")},
		{Tool: "execute_command", Action: "deny", CommandContains: new("push"), CommandPrefix: []string{"git"}},
		{Tool: "execute_command", Action: "deny", CommandContains: new("push"), CommandRegex: new("git")},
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

func TestEmptyCommandSelectorsFromTOMLFailClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	check := func(data string, valid bool) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.LoadFrom(path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = New(cfg.Permissions)
		if (err == nil) != valid {
			t.Errorf("valid=%v for %s, got %v", valid, data, err)
		}
	}
	for _, selector := range []string{"command_regex", "command_contains"} {
		for _, action := range []string{"allow", "ask", "deny"} {
			rule := fmt.Sprintf("[[permissions.rules]]\ntool='execute_command'\naction='%s'\n", action)
			check(rule, true)
			check(rule+selector+"=''", false)
			check(rule+selector+"=''\ncommand='echo ok'", false)
			check(rule+selector+"='echo'", action != "allow")
		}
		check(fmt.Sprintf("permissions.rules=[{ tool='execute_command', action='allow', %s='' }]", selector), false)
	}
	check("[[permissions.rules]]\ntool='execute_command'\naction='deny'\ncommand_regex=''\ncommand_contains='echo'", false)
}
