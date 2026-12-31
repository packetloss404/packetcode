package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/mcp"
	"github.com/packetcode/packetcode/internal/tools"
)

// tailLogLineCount is the number of trailing stderr log lines shown by
// /mcp logs <name>. Matches the spec's 50-line window.
const tailLogLineCount = 50

// maxMCPLogTailBytes bounds how much of an append-only MCP stderr log
// /mcp logs reads into memory. The command is a diagnostic tail, not a
// full log viewer.
const maxMCPLogTailBytes = 256 * 1024

// handleMCPCommand routes the /mcp slash command. Empty args renders
// the configured-servers table; `logs <name>` tails the named server's
// stderr log.
func (a *App) handleMCPCommand(args []string) (tea.Model, tea.Cmd) {
	sub, name, err := parseMCPArgs(args)
	if err != nil {
		a.conversation.AppendSystem("mcp: " + err.Error())
		return a, nil
	}
	// Keep saved settings accessible even if no server started this time.
	if sub == "select" || sub == "budget" {
		return a.handleMCPSession(sub, args[1:])
	}
	if a.mcp == nil {
		a.conversation.AppendSystem("mcp: manager not available")
		return a, nil
	}
	switch sub {
	case "":
		table := renderMCPTable(a.mcp.Reports(), a.mcp.Clients())
		if s := a.mcpSelection(); s.configured() {
			table += "\n" + s.summary() + "\n/mcp select to inspect tools · /mcp budget to inspect the cap"
		}
		a.conversation.AppendSystem(table)
		return a, nil
	case "status":
		out, ok := renderMCPStatus(name, a.mcp.Reports(), a.mcp.Clients())
		if !ok {
			a.conversation.AppendSystem(fmt.Sprintf("mcp status: no server named %s", name))
			return a, nil
		}
		a.conversation.AppendSystem(out)
		return a, nil
	case "tools":
		out, ok := renderMCPTools(name, a.mcp.Reports(), a.mcp.Clients())
		if !ok {
			a.conversation.AppendSystem(fmt.Sprintf("mcp tools: no server named %s", name))
			return a, nil
		}
		if s := a.mcpSelection(); s.configured() {
			out += "\n/mcp select shows which tools are included in this chat."
		}
		a.conversation.AppendSystem(out)
		return a, nil
	case "logs":
		if report, ok := findMCPReport(a.mcp.Reports(), name); ok && report.Remote {
			a.conversation.AppendSystem("Remote MCP has no process log. Use /mcp status " + name)
			return a, nil
		}
		if _, ok := a.mcp.Client(name); !ok && !mcpReportExists(a.mcp.Reports(), name) {
			a.conversation.AppendSystem(fmt.Sprintf("mcp logs: no server named %s", name))
			return a, nil
		}
		out, err := tailMCPLog(name, tailLogLineCount)
		if err != nil {
			a.conversation.AppendSystem("mcp logs: " + err.Error())
			return a, nil
		}
		a.conversation.AppendSystem(out)
		return a, nil
	case "restart":
		report, exists := findMCPReport(a.mcp.Reports(), name)
		if !exists {
			a.conversation.AppendSystem(fmt.Sprintf("mcp restart: no server named %s", name))
			return a, nil
		}
		if report.Status == "disabled" {
			a.conversation.AppendSystem(mcpRecoveryHint(name, report.Status))
			return a, nil
		}
		a.conversation.AppendSystem(fmt.Sprintf("mcp restart: reconnecting %s…", name))
		manager := a.mcp
		return a, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			report, client, previous, err := manager.Restart(ctx, name)
			return mcpRestartedMsg{
				Name:     name,
				Report:   report,
				Client:   client,
				Previous: previous,
				Err:      err,
			}
		}
	}
	// Unreachable: parseMCPArgs rejects any other shape.
	a.conversation.AppendSystem("mcp: unexpected subcommand")
	return a, nil
}

func unregisterMCPClientTools(registry *tools.Registry, client *mcp.Client) {
	if registry == nil || client == nil {
		return
	}
	for _, serverTool := range client.Tools() {
		alias := mcp.ToolAlias(client.Name(), serverTool.Name)
		registered, ok := registry.Get(alias)
		if !ok {
			continue
		}
		adapter, ok := registered.(*mcp.McpTool)
		if ok && adapter.ServerName() == client.Name() {
			registry.Unregister(alias)
		}
	}
}

func mcpReportExists(reports []mcp.StartupReport, name string) bool {
	for _, r := range reports {
		if r.Name == name {
			return true
		}
	}
	return false
}

// renderMCPTable formats a monospace ASCII table of configured MCP
// servers. Empty reports produces the "nothing configured" sentinel.
func renderMCPTable(reports []mcp.StartupReport, clients []*mcp.Client) string {
	if len(reports) == 0 {
		return "no MCP servers configured (add [mcp.<name>] to ~/.packetcode/config.toml)"
	}
	// Build a name→client map so we can pull live pid + command details
	// from the Client (rather than rely solely on the static report).
	byName := map[string]*mcp.Client{}
	for _, c := range clients {
		if c != nil {
			byName[c.Name()] = c
		}
	}

	var b strings.Builder
	b.WriteString("MCP servers\n")
	b.WriteString(padRight("NAME", 12))
	b.WriteString(" ")
	b.WriteString(padRight("STATE", 10))
	b.WriteString(" ")
	b.WriteString(padRight("TOOLS", 6))
	b.WriteString(" ")
	b.WriteString(padRight("PID", 7))
	b.WriteString(" ")
	b.WriteString("COMMAND")
	b.WriteString("\n")

	for _, r := range reports {
		status := r.Status
		pid := "-"
		if status == "running" {
			if c, ok := byName[r.Name]; !ok || c == nil || !c.IsAlive() {
				status = "exited"
			} else if r.PID > 0 {
				pid = fmt.Sprintf("%d", r.PID)
			}
		}
		tools := fmt.Sprintf("%d", r.ToolCount)
		r.Status = status
		command := commandForReport(r)

		fmt.Fprintf(&b, "%s %s %s %s %s\n",
			padRight(r.Name, 12),
			padRight(trunc(status, 10), 10),
			padRight(tools, 6),
			padRight(pid, 7),
			command,
		)
	}
	return strings.TrimRight(b.String(), "\n")
}

func renderMCPStatus(name string, reports []mcp.StartupReport, clients []*mcp.Client) (string, bool) {
	report, ok := findMCPReport(reports, name)
	if !ok {
		return "", false
	}
	client := findMCPClient(clients, name)
	status := report.Status
	pid := report.PID
	lastErr := report.Err
	if status == "running" {
		if client == nil || !client.IsAlive() {
			status = "exited"
			pid = -1
			if client != nil {
				// Waited rather than sampled, so a dead server reports its
				// exit status instead of the EOF that preceded it.
				if reason := client.DeathReasonWithin(mcp.DeathReasonWait); reason != nil {
					lastErr = reason.Error()
				}
			}
		}
	}
	if report.TimeoutSec <= 0 {
		report.TimeoutSec = 10
	}
	auth := report.Auth
	if auth == "" {
		auth = "none"
	}
	serverInfo := "-"
	if client != nil {
		info := client.ServerInfo()
		if info.Name != "" || info.Version != "" {
			serverInfo = strings.TrimSpace(info.Name + " " + info.Version)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "MCP server %s\n", name)
	fmt.Fprintf(&b, "state: %s\n", status)
	if health := report.Health(); health != "" && health != status {
		fmt.Fprintf(&b, "connection: %s\n", health)
	}
	fmt.Fprintf(&b, "pid: %s\n", pidString(pid))
	fmt.Fprintf(&b, "tools: %d\n", report.ToolCount)
	fmt.Fprintf(&b, "timeout: %ds\n", report.TimeoutSec)
	fmt.Fprintf(&b, "auth: %s\n", auth)
	fmt.Fprintf(&b, "server: %s\n", serverInfo)
	if report.Remote {
		fmt.Fprintf(&b, "transport: Streamable HTTP\norigin: %s\n", report.RemoteOrigin)
	} else {
		fmt.Fprintf(&b, "command: %s\n", report.Command)
	}
	if lastErr != "" {
		fmt.Fprintf(&b, "last error: %s\n", lastErr)
	}
	if report.Remote {
		b.WriteString(remoteRecoveryHint(name, status))
		return b.String(), true
	}
	fmt.Fprintf(&b, "logs: /mcp logs %s", name)
	if hint := mcpRecoveryHint(name, status); hint != "" {
		fmt.Fprintf(&b, "\n%s", hint)
	}
	return b.String(), true
}

func renderMCPTools(name string, reports []mcp.StartupReport, clients []*mcp.Client) (string, bool) {
	report, ok := findMCPReport(reports, name)
	if !ok {
		return "", false
	}
	client := findMCPClient(clients, name)
	if client == nil || !client.IsAlive() {
		status := report.Status
		if status == "running" {
			status = "exited"
		}
		hint := mcpRecoveryHint(name, status)
		if report.Remote {
			hint = remoteRecoveryHint(name, status)
		}
		return fmt.Sprintf("MCP tools for %s\nserver is not running\n%s", name, hint), true
	}
	serverTools := client.Tools()
	if len(serverTools) == 0 {
		return fmt.Sprintf("MCP tools for %s\n(no tools)", name), true
	}
	var b strings.Builder
	fmt.Fprintf(&b, "MCP tools for %s\n", name)
	for _, t := range serverTools {
		desc := strings.TrimSpace(t.Description)
		if desc == "" {
			desc = "(no description)"
		}
		fmt.Fprintf(&b, "- %s — %s\n", mcp.ToolAlias(name, t.Name), trunc(desc, 72))
	}
	return strings.TrimRight(b.String(), "\n"), true
}

func mcpRecoveryHint(name, status string) string {
	switch status {
	case "disabled":
		path, err := config.ConfigPath()
		if err != nil {
			path = "your PacketCode config.toml"
		}
		return fmt.Sprintf("MCP server %s is disabled. Set enabled = true under [mcp.%s] in %s, then restart PacketCode to load the change.", name, name, path)
	case "failed", "exited":
		return fmt.Sprintf("Inspect /mcp logs %s, then use /mcp restart %s to reconnect after fixing the problem. Configuration changes require restarting PacketCode. Reconnecting does not rerun a failed tool call.", name, name)
	default:
		return ""
	}
}

func remoteRecoveryHint(name, status string) string {
	if status == "disabled" {
		return mcpRecoveryHint(name, status)
	}
	return "Manual reconnect: /mcp restart " + name + ". No calls are replayed. Restart PacketCode after editing configuration."
}

func formatMCPRestartError(name string, report mcp.StartupReport, err error) string {
	message := "mcp restart: " + err.Error()
	if report.Remote {
		return message + "\n" + remoteRecoveryHint(name, report.Status)
	}
	if hint := mcpRecoveryHint(name, report.Status); hint != "" {
		message += "\n" + hint
	}
	return message
}

func findMCPReport(reports []mcp.StartupReport, name string) (mcp.StartupReport, bool) {
	for _, r := range reports {
		if r.Name == name {
			return r, true
		}
	}
	return mcp.StartupReport{}, false
}

func findMCPClient(clients []*mcp.Client, name string) *mcp.Client {
	for _, c := range clients {
		if c != nil && c.Name() == name {
			return c
		}
	}
	return nil
}

func pidString(pid int) string {
	if pid <= 0 {
		return "-"
	}
	return fmt.Sprintf("%d", pid)
}

// commandForReport returns the COMMAND column text for a StartupReport.
// Failed and exited servers prefer their error message. Other states
// show the configured command when available.
func commandForReport(r mcp.StartupReport) string {
	const maxWidth = 48
	if r.Remote && r.RemoteOrigin != "" {
		return "HTTP " + r.RemoteOrigin
	}
	switch r.Status {
	case "failed", "exited":
		msg := r.Err
		if msg == "" {
			msg = r.Status
		}
		return trunc(msg, maxWidth)
	case "disabled":
		if r.Command == "" {
			return "(disabled)"
		}
		return trunc(r.Command, maxWidth)
	default:
		return trunc(r.Command, maxWidth)
	}
}

// trunc is defined in app.go. padRight lives in slashcmd_help.go. Both
// are package-level helpers and are reused here.

// tailMCPLog reads the per-server stderr log file and returns its last
// `n` lines framed by a header + footer so the user can see where the
// snippet starts and ends. Missing-log-file produces an error whose
// message includes the expected path.
func tailMCPLog(name string, n int) (string, error) {
	path, err := config.MCPLogPath(name)
	if err != nil {
		return "", fmt.Errorf("resolve log path: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("no log file at %s", path)
		}
		return "", fmt.Errorf("stat %s: %w", path, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s is a directory, not a log file", path)
	}
	lines, err := readLastLines(path, n)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "── mcp-%s.log (last %d lines) ──\n", name, n)
	for _, ln := range lines {
		b.WriteString(redactMCPLogLine(ln))
		b.WriteString("\n")
	}
	b.WriteString("── end ──")
	return b.String(), nil
}

// readLastLines reads at most the last maxMCPLogTailBytes from path and
// returns its last n lines in original order.
func readLastLines(path string, n int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if size == 0 || n <= 0 {
		return nil, nil
	}

	start := int64(0)
	if size > maxMCPLogTailBytes {
		start = size - maxMCPLogTailBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.TrimRight(text, "\n")
	if start > 0 {
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			text = text[i+1:]
		}
	}
	if text == "" {
		return nil, nil
	}
	all := strings.Split(text, "\n")
	if len(all) <= n {
		return all, nil
	}
	return all[len(all)-n:], nil
}

func redactMCPLogLine(line string) string {
	return mcp.RedactSensitiveText(line)
}
