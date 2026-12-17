package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/tools"
)

// NewTool takes a snapshot before the UI starts modifying the config. Neither
// the config, the builder nor the operator report survives in the tool. In
// particular the model cannot turn a diagnostic request into a host probe.
func (b Builder) NewTool(cfg *config.Config) tools.Tool {
	b.configOnly = true
	var r Report
	AddConfigCompatCheck(&r, cfg)
	// The CLI also consults the on-disk Codex catalog. Keep this check
	// restricted to settings available in memory.
	addConfigValidationCheck(&r, append(cfg.ValidationProblems(), b.OfflineProviderProblems(cfg)...))
	b.AddProviderChecks(&r, cfg)
	b.AddMCPChecks(&r, cfg, "")
	AddPermissionChecks(&r, cfg)
	addAutomationChecks(&r, cfg)
	AddIntegrationChecks(&r, cfg)
	return &diagnosticTool{report: projectChecks(r)}
}

type diagnosticTool struct{ report modelReport }

type modelReport struct {
	SchemaVersion int              `json:"schema_version"`
	Scope         string           `json:"scope"`
	Status        string           `json:"status"`
	Providers     *ProviderSummary `json:"provider_summary,omitempty"`
	Checks        []Check          `json:"checks"`
}

// Keys and text are fixed. Even IDs, messages, remediation advice and URLs
// in the operator report can contain user-supplied names or private paths.
var diagnosticLabels = map[string]string{
	"config.compatibility":          "Recognized configuration settings",
	"config.validation":             "Configuration values and required environment",
	"config.default_provider":       "Default provider configuration",
	"config.default_model":          "Default model configuration",
	"permissions.profile":           "Configured permission profile",
	"permissions.config":            "Permission rules",
	"approvals.trust_mode":          "Legacy trust mode (warn means enabled)",
	"automation.statusline":         "Status line configuration",
	"automation.hooks":              "Hook configuration",
	"integrations.packet_computers": "Packet Computers",
	"integrations.sugar":            "Sugar",
	"integrations.acp":              "ACP",
	"integrations.conduit_shadow":   "Conduit shadow",
}

var sections = []string{"config", "providers", "mcp", "permissions", "approvals", "automation", "integrations"}

var diagnosticAdvice = map[string]string{
	"config.compatibility":    "Check for unknown settings or a newer configuration schema.",
	"config.validation":       "Review option values and required environment variables.",
	"config.default_provider": "Check the default provider, its endpoint and whether its credential is configured.",
	"config.default_model":    "Choose a supported model with /model.",
	"providers.config":        "Review provider credentials, endpoint settings and model overrides.",
	"mcp.config":              "Review server configuration, required environment and HTTP trust settings.",
	"permissions.config":      "Check the permission profile and rule actions.",
	"approvals.trust_mode":    "Disable legacy trust mode unless automatic approval is intentional.",
}

func projectChecks(r Report) modelReport {
	summary := summarizeProviders(r.Checks)
	out := modelReport{SchemaVersion: 1, Scope: "startup_configuration", Providers: &summary}
	providers, servers := OK, OK
	for _, c := range r.Checks {
		switch c.Status {
		case OK, Warn, Fail, Skip:
		default:
			continue
		}
		switch c.Section {
		case "providers":
			providers = combineStatus(providers, c.Status)
		case "mcp":
			servers = combineStatus(servers, c.Status)
		default:
			if label, ok := diagnosticLabels[c.ID]; ok {
				section, _, _ := strings.Cut(c.ID, ".")
				out.Checks = append(out.Checks, Check{ID: c.ID, Section: section, Status: c.Status, Message: label})
			}
		}
	}
	// Dynamic provider and MCP server names stay local. Collapse each group
	// so even extremely large configurations have a fixed output bound.
	out.Checks = append(out.Checks,
		Check{ID: "providers.config", Section: "providers", Status: providers, Message: "Provider settings, no connectivity or account probes"},
		Check{ID: "mcp.config", Section: "mcp", Status: servers, Message: "MCP settings, executables and servers unchecked"},
	)
	for i, c := range out.Checks {
		if c.Status == Fail || c.Status == Warn {
			out.Checks[i].Fix = diagnosticAdvice[c.ID]
		}
	}
	out.Status = overallStatus(out.Checks)
	return out
}

func (*diagnosticTool) Name() string           { return "doctor" }
func (*diagnosticTool) RequiresApproval() bool { return false }
func (*diagnosticTool) Description() string {
	return "Diagnose PacketCode startup settings using sanitized offline checks. Pass {} for all sections. Changes after startup, credentials on disk, live services and host probes are not checked."
}
func (*diagnosticTool) Schema() json.RawMessage {
	choices, _ := json.Marshal(sections)
	return json.RawMessage(fmt.Sprintf(`{"type":"object","additionalProperties":false,"properties":{"check":{"type":"string","enum":%s}}}`, choices))
}

func (t *diagnosticTool) Execute(ctx context.Context, params json.RawMessage) (tools.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return tools.ToolResult{}, err
	}
	bad := tools.ToolResult{IsError: true, Content: "doctor: expected {} or one supported check section"}
	var args map[string]string
	if len(params) > 256 || json.Unmarshal(params, &args) != nil || args == nil || len(args) > 1 {
		return bad, nil
	}
	report := t.report
	if len(args) == 1 {
		section := args["check"]
		if !slices.Contains(sections, section) {
			return bad, nil
		}
		report.Checks = []Check{}
		for _, check := range t.report.Checks {
			if check.Section == section {
				report.Checks = append(report.Checks, check)
			}
		}
		if section != "providers" {
			report.Providers = nil
		}
		report.Status = overallStatus(report.Checks)
	}
	body, err := json.Marshal(report)
	if err != nil {
		return tools.ToolResult{}, err
	}
	return tools.ToolResult{Content: string(body), Metadata: map[string]any{"summary": report.summary()}}, nil
}

func (r modelReport) summary() string {
	if len(r.Checks) == 0 {
		return "No startup settings for this section"
	}
	parts := []string{"Startup settings"}
	for _, c := range r.Checks {
		if c.Status == Warn || c.Status == Fail {
			parts = append(parts, c.Status+" "+c.ID)
		}
	}
	if len(parts) == 1 {
		parts = append(parts, "no issues reported")
	}
	return strings.Join(parts, " · ")
}
