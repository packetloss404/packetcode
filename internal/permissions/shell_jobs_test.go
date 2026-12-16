package permissions

import (
	"encoding/json"
	"testing"
)

func TestSessionShellGrantsSeparateExecutionModes(t *testing.T) {
	normal := Request{ToolName: "execute_command", RequiresApproval: true, Params: json.RawMessage(`{"command":"run"}`)}
	background := Request{ToolName: "execute_command", RequiresApproval: true, Params: json.RawMessage(`{"command":"run","background":true}`)}
	base := DefaultPolicy()
	fg := base.WithCommandRule("run", DecisionAllow)
	bg := base.WithShellRule("run", DecisionAllow, true)
	assertDecision(t, fg, normal, DecisionAllow)
	assertDecision(t, fg, background, DecisionAsk)
	assertDecision(t, bg, normal, DecisionAsk)
	assertDecision(t, bg, background, DecisionAllow)
	deny := bg.WithCommandRule("run", DecisionDeny).WithProfile(ProfileFull)
	assertDecision(t, deny, normal, DecisionDeny)
	assertDecision(t, deny, background, DecisionDeny)
	plan := bg.WithProfile(ProfileSafe)
	assertDecision(t, plan, background, DecisionDeny)
	assertDecision(t, plan, Request{ToolName: "job_kill", RequiresApproval: true}, DecisionDeny)
	assertDecision(t, plan, Request{ToolName: "job_output"}, DecisionAllow)
	assertDecision(t, plan, Request{ToolName: "job_status"}, DecisionAllow)
	assertDecision(t, base, Request{ToolName: "job_kill", RequiresApproval: true}, DecisionAsk)
}
