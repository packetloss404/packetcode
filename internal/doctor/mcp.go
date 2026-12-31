package doctor

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/mcp"
	"github.com/packetcode/packetcode/internal/redact"
)

func (b Builder) AddMCPChecks(r *Report, cfg *config.Config, cwd string) {
	servers := cfg.MCPServers()
	if len(servers) == 0 {
		r.add("mcp.none", "mcp", OK, "no MCP servers configured", "", "", "docs/mcp.md")
		return
	}
	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		entry := servers[name]
		if entry.HasRemoteConfig() {
			checkHTTPMCP(r, b.HTTPServer(name, entry))
			continue
		}
		id := "mcp." + name
		if _, err := config.MCPLogFileName(name); err != nil {
			r.add(id+".name", "mcp", Fail, "MCP server name is invalid", err.Error(), "Use only letters, digits, '_' or '-'", "docs/mcp.md")
			continue
		}
		timeout := entry.TimeoutSec
		if timeout <= 0 {
			timeout = b.MCPTimeoutSec
		}
		if !entry.IsEnabled() {
			r.add(id, "mcp", Skip, name+" disabled", fmt.Sprintf("timeout %ds", timeout), "", "docs/mcp.md")
			continue
		}
		if missing := missingEnvFrom(entry.EnvFrom); len(missing) > 0 {
			r.add(id+".env_from", "mcp", Warn, name+" env_from variable missing", strings.Join(missing, ", "), "Export the variable or remove it from [mcp."+name+"].env_from", "docs/mcp.md")
		}
		command := strings.TrimSpace(entry.Command)
		if command == "" {
			r.add(id+".command", "mcp", Fail, name+" command missing", "enabled server has no command", "Set command or enabled = false under [mcp."+name+"]", "docs/mcp.md")
			continue
		}
		if b.configOnly {
			r.add(id, "mcp", OK, "command configured, executable unchecked", "", "", "")
			continue
		}
		auth := mcpAuthSummary(entry.Env, entry.EnvFrom)
		resolved, err := resolveCommand(command, cwd)
		if err != nil {
			r.add(id+".command", "mcp", Fail, name+" command not runnable", err.Error()+"; "+auth, "Install "+command+" or disable [mcp."+name+"]", "docs/mcp.md")
			continue
		}
		detail := fmt.Sprintf("%s %s; timeout %ds; %s", resolved, strings.Join(redactCommandArgs(entry.Args), " "), timeout, auth)
		r.add(id, "mcp", OK, name+" static config valid", strings.TrimSpace(detail), "", "docs/mcp.md")
	}
}

func redactURLUserInfo(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Host == "" && strings.Contains(raw, "@")) {
		return "[REDACTED]"
	}
	if u.User != nil {
		if password, ok := u.User.Password(); ok && password != "" && u.User.Username() != "" {
			u.User = url.UserPassword(u.User.Username(), "[REDACTED]")
		} else {
			u.User = url.User("[REDACTED]")
		}
	}
	u.Fragment, u.RawFragment = "", ""
	u.RawQuery = redactURLQuery(u.RawQuery)
	return u.String()
}

func redactURLQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "[REDACTED]"
	}
	for key := range values {
		if secretArgName(key) {
			values[key] = []string{"[REDACTED]"}
		}
	}
	return values.Encode()
}

func redactCommandArgs(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	out := make([]string, len(args))
	redactNext := false
	for i, arg := range args {
		if redactNext {
			out[i] = "[REDACTED]"
			redactNext = false
			continue
		}
		// Keep only plain flag names. URLs can contain secrets before
		// their first '=' and headers can carry a token in the same arg.
		key, value, inline := strings.Cut(arg, "=")
		flag := strings.TrimPrefix(key, "/")
		secretFlag := !strings.ContainsAny(flag, ":/ \t\r\n") && secretArgName(flag)
		if inline && secretFlag {
			out[i] = key + "=[REDACTED]"
			if value == "" {
				out[i] = key + "="
			}
			continue
		}
		if strings.Contains(arg, "://") || redact.Common(arg) != arg {
			out[i] = "[REDACTED]"
			continue
		}
		out[i] = arg
		redactNext = secretFlag
	}
	return out
}

func secretArgName(arg string) bool {
	arg = strings.TrimLeft(strings.ToLower(strings.TrimSpace(arg)), "-/")
	if redact.SensitiveField(arg) {
		return true
	}
	arg = strings.ReplaceAll(arg, "_", "-")
	for _, marker := range []string{"api-key", "apikey", "token", "secret", "password", "passwd", "pwd", "bearer"} {
		if arg == marker || strings.HasSuffix(arg, "-"+marker) || strings.Contains(arg, marker) {
			return true
		}
	}
	return false
}

func resolveCommand(command, cwd string) (string, error) {
	if strings.ContainsAny(command, `/\`) {
		path := command
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		info, err := os.Stat(path)
		if err != nil {
			return "", fmt.Errorf("command %q not found: %w", command, err)
		}
		if info.IsDir() {
			return "", fmt.Errorf("command %q is a directory", command)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
			return "", fmt.Errorf("command %q is not executable", command)
		}
		return path, nil
	}
	path, err := exec.LookPath(command)
	if err != nil {
		return "", fmt.Errorf("command %q not found in PATH", command)
	}
	return path, nil
}

func mcpAuthSummary(env map[string]string, envFrom []string) string {
	if len(env) == 0 && len(envFrom) == 0 {
		return "auth:none"
	}
	keys := make([]string, 0, len(env)+len(envFrom))
	for k := range env {
		keys = append(keys, k)
	}
	for _, k := range envFrom {
		k = strings.TrimSpace(k)
		if k != "" {
			label := "from:" + k
			if _, ok := os.LookupEnv(k); !ok {
				label += ":missing"
			}
			keys = append(keys, label)
		}
	}
	sort.Strings(keys)
	return "auth:env:" + strings.Join(keys, ",")
}

func missingEnvFrom(envFrom []string) []string {
	var missing []string
	seen := map[string]bool{}
	for _, name := range envFrom {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if _, ok := os.LookupEnv(name); !ok {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return missing
}

func checkHTTPMCP(r *Report, sc mcp.ServerConfig) {
	const doc = "docs/mcp.md#streamable-http"
	name := mcp.SafeServerName(sc)
	id := "mcp." + name
	if !sc.Enabled {
		r.add(id, "mcp", Skip, "Streamable HTTP disabled", "", "", doc)
		return
	}
	validated, err := mcp.ValidateRemoteConfig(sc)
	if err != nil {
		// Parse errors can contain URL userinfo, query parameters or a
		// malformed header. Never print the raw contract or the error.
		r.add(id, "mcp", Fail, "invalid Streamable HTTP trust contract", "server blocked before network access",
			"Check [mcp."+name+".http] against the complete example and remove stdio fields", doc)
		return
	}
	if _, err := mcp.BindRemoteConfig(sc); err != nil {
		r.add(id, "mcp", Fail, "remote MCP credential unavailable or invalid", "server blocked before network access",
			"Export the named credential_env variable with a valid bearer value", doc)
		return
	}
	h := sc.RemoteHTTP
	detail := fmt.Sprintf("%s · classes %v · TLS %s · proxy %s · %s · redirects %s (%d) · auth %s · approval %s · reconnect %s · timeout %s · bytes response/event/header/output %d/%d/%d/%d",
		validated.TargetOrigin(), validated.AllowedAddressClasses(), h.TLSMode, h.ProxyMode, h.CompressionMode,
		h.RedirectMode, h.MaxRedirectHops, h.CredentialMode, h.ApprovalScope, h.ReconnectMode, h.Timeout,
		h.Limits.MaxResponseBytes, h.Limits.MaxEventBytes, h.Limits.MaxHeaderBytes, h.Limits.MaxOutputBytes)
	r.add(id, "mcp", OK, "Streamable HTTP contract valid offline", detail, "", doc)
}
