package agent

import "github.com/packetcode/packetcode/internal/provider"

// HistoryPreview exposes counts only. It excludes the next user input and
// transient attachments but includes the active system instructions.
type HistoryPreview struct {
	Messages, ToolResults, ReasoningKept, ReasoningOmitted int
	InputTokens, Tools                                     int
}

func (a *Agent) PreviewHistory(prov provider.Provider, model string) (HistoryPreview, bool) {
	if a == nil || a.session == nil || prov == nil {
		return HistoryPreview{}, false
	}
	cur := a.session.Current()
	if cur == nil {
		return HistoryPreview{}, false
	}
	req, _ := a.chatRequest(prov, model, cur)
	var preview HistoryPreview
	for _, m := range cur.Messages {
		if m.Reasoning != "" {
			preview.ReasoningOmitted++
		}
	}
	for _, m := range req.Messages {
		if m.Role != provider.RoleSystem {
			preview.Messages++
		}
		if m.Role == provider.RoleTool {
			preview.ToolResults++
		}
		if m.Reasoning != "" {
			preview.ReasoningKept++
			preview.ReasoningOmitted--
		}
	}
	preview.Tools = len(req.Tools)
	var cm ContextManager
	preview.InputTokens = cm.EstimateProviderRequest(prov, model, "", req.Messages, req.Tools).Total
	return preview, true
}
