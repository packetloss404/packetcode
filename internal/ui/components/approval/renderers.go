package approval

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/packetcode/packetcode/internal/computers"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/components/diff"
	"github.com/packetcode/packetcode/internal/ui/theme"
)

// RenderContext is the input to a BodyRenderer. The registry dispatch
// keeps the approval Model itself decoupled from tool specifics — a
// future `execute_command` renderer (shell syntax highlighting, say)
// would just drop a new entry into the map.
type RenderContext struct {
	Tool      tools.Tool
	Arguments string
	Width     int
}

// BodyRenderer returns the body portion of the approval modal. The
// header + action row are added by Model.View around this.
type BodyRenderer func(RenderContext) string

var renderers = map[string]BodyRenderer{
	"write_file":      renderWriteFile,
	"patch_file":      renderPatchFile,
	"execute_command": renderExecuteCommand,
	"web_search":      renderWebSearch,
}

func renderWebSearch(ctx RenderContext) string {
	search, ok := ctx.Tool.(*tools.WebSearchTool)
	if !ok {
		return theme.StyleError.Render("Unknown search tool. Reject this request.")
	}
	query, count, valid := search.PreviewSearch(json.RawMessage(ctx.Arguments))
	if !valid {
		return theme.StyleError.Render("Invalid or sensitive search query. Reject this request.")
	}
	return strings.Join([]string{
		theme.StyleDim.Render("POST " + tools.BraveWebSearchEndpoint),
		theme.StylePrimary.Render(strconv.Quote(query)),
		theme.StyleDim.Render(fmt.Sprintf("Up to %d results. This sends the query to Brave and may incur charges.", count)),
	}, "\n")
}

// Register is the extension point for future tool-specific renderers.
// Not used today but documented so the next person doesn't have to
// learn the registry shape by archaeology.
func Register(toolName string, r BodyRenderer) { renderers[toolName] = r }

type writeDiffPreviewer interface {
	PreviewDiff(path, content string) (string, bool, error)
}

type patchDiffPreviewer interface {
	PreviewPatchDiff(path string, patches []tools.PatchOp) (string, error)
}

func renderWriteFile(ctx RenderContext) string {
	var params struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(ctx.Arguments), &params); err != nil {
		return renderDiffErrorFallback(err, ctx.Arguments)
	}
	wt, ok := ctx.Tool.(writeDiffPreviewer)
	if !ok {
		return summariseParams(ctx.Arguments)
	}

	unified, newFile, err := wt.PreviewDiff(params.Path, params.Content)
	if err != nil {
		return renderDiffErrorFallback(err, params.Content)
	}

	switch {
	case newFile:
		m := diff.NewFile(visibleApprovalText(params.Path), visibleApprovalText(params.Content))
		return renderDiffWithHeader(m, params.Path+" (new file)")
	case unified == "":
		return theme.StyleDim.Render(fmt.Sprintf("%s — no changes (proposed content matches current file)", visibleApprovalText(params.Path)))
	default:
		m, parseErr := diff.Parse(visibleApprovalText(unified))
		if parseErr != nil {
			return renderDiffErrorFallback(parseErr, params.Content)
		}
		return renderDiffWithHeader(m, params.Path)
	}
}

func renderPatchFile(ctx RenderContext) string {
	var params struct {
		Path    string          `json:"path"`
		Patches []tools.PatchOp `json:"patches"`
	}
	if err := json.Unmarshal([]byte(ctx.Arguments), &params); err != nil {
		return renderDiffErrorFallback(err, ctx.Arguments)
	}
	pt, ok := ctx.Tool.(patchDiffPreviewer)
	if !ok {
		return summariseParams(ctx.Arguments)
	}

	unified, err := pt.PreviewPatchDiff(params.Path, params.Patches)
	if err != nil {
		return renderDiffErrorFallback(err, ctx.Arguments)
	}

	m, parseErr := diff.Parse(visibleApprovalText(unified))
	if parseErr != nil {
		return renderDiffErrorFallback(parseErr, ctx.Arguments)
	}
	return renderDiffWithHeader(m, params.Path)
}

func renderExecuteCommand(ctx RenderContext) string {
	var params struct {
		Command    string `json:"command"`
		CWD        string `json:"cwd"`
		TimeoutSec int    `json:"timeout_sec"`
		Background bool   `json:"background"`
	}
	if err := json.Unmarshal([]byte(ctx.Arguments), &params); err != nil {
		return summariseParams(ctx.Arguments)
	}
	timeout := params.TimeoutSec
	if timeout <= 0 {
		timeout = 60
	}
	if timeout > 600 {
		timeout = 600
	}
	cwd := strings.TrimSpace(params.CWD)
	if cwd == "" {
		cwd = "(project root)"
	}
	info := tools.DetectShellRuntime()
	runtimeName := info.Default
	note := "Review shell syntax and side effects before approving."
	if info.OS == "windows" {
		note += " PowerShell, WSL, and Git Bash require an explicit invocation."
	}
	if tool, ok := ctx.Tool.(*tools.ExecuteCommandTool); ok && tool.Backend != nil && tool.Backend.Kind() == computers.KindSSH {
		runtimeName = "remote POSIX login shell"
		note = "Review shell syntax and side effects on the remote computer before approving."
	}
	lifetime := fmt.Sprintf("timeout: %ds", timeout)
	if params.Background {
		lifetime = "background until session ends or stopped"
		if params.TimeoutSec != 0 {
			lifetime = fmt.Sprintf("background · timeout: %ds", params.TimeoutSec)
		}
		note = "This shell continues after the current turn. " + note
	}
	lines := []string{
		renderLines(theme.StylePrimary, "$ "+visibleApprovalText(params.Command)),
		renderLines(theme.StyleDim, fmt.Sprintf("cwd: %s · %s · runtime: %s", visibleApprovalText(cwd), lifetime, runtimeName)),
		theme.StyleWarning.Render(note),
	}
	return strings.Join(lines, "\n")
}

// renderDiffWithHeader lays out header badge + stats line + blank line
// + rendered diff. The label is the tool-specific subject (path, or
// "path (new file)").
func renderDiffWithHeader(m diff.Model, label string) string {
	added, removed := m.Stats()
	stats := theme.StyleDim.Render(fmt.Sprintf("+%d \u2212%d", added, removed))
	subject := theme.StylePrimary.Render(visibleApprovalText(label))
	body := m.View()
	parts := []string{subject + "  " + stats}
	if body != "" {
		parts = append(parts, "", body)
	}
	return strings.Join(parts, "\n")
}

// The approval viewport wraps and pages the entire preview, including
// fallbacks. Omitting the middle of a write could conceal a change.
func renderDiffErrorFallback(err error, preview string) string {
	head := theme.StyleError.Render("! could not compute diff: " + visibleApprovalText(err.Error()))
	if preview == "" {
		return head
	}
	return head + "\n\n" + visibleApprovalText(preview)
}

// Keep controls visible as escaped text rather than letting them erase or
// overwrite approval details. This runs after JSON decoding, only on display
// text: the request and the bytes passed to diff previewers remain unchanged.
func visibleApprovalText(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	var out strings.Builder
	for _, r := range value {
		if (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Bidi_Control, r) {
			quoted := strconv.QuoteRune(r)
			out.WriteString(quoted[1 : len(quoted)-1])
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}
