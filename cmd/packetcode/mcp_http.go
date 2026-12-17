package main

import (
	"bytes"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/mcp"
)

// A dedicated [mcp.NAME.http] table keeps stdio settings out of the
// transport. All decisions (even false and zero) must be present.
type httpMCPSettings struct {
	URL                   string                    `toml:"url"`
	AllowedOrigins        []string                  `toml:"allowed_origins"`
	AllowedAddressClasses []mcp.AddressClass        `toml:"allowed_address_classes"`
	AllowPlainHTTP        *bool                     `toml:"allow_plain_http"`
	Redirects             mcp.RedirectMode          `toml:"redirects"`
	MaxRedirectHops       *int                      `toml:"max_redirect_hops"`
	Proxy                 mcp.RemoteProxyMode       `toml:"proxy"`
	TLS                   mcp.RemoteTLSMode         `toml:"tls"`
	Compression           mcp.RemoteCompressionMode `toml:"compression"`
	Credential            mcp.RemoteCredentialMode  `toml:"credential"`
	CredentialEnv         string                    `toml:"credential_env"`
	Approval              mcp.RemoteApprovalScope   `toml:"approval"`
	TimeoutSec            int                       `toml:"timeout_sec"`
	Reconnect             mcp.RemoteReconnectMode   `toml:"reconnect"`
	MaxReconnectAttempts  *int                      `toml:"max_reconnect_attempts"`
	MaxResponseBytes      int64                     `toml:"max_response_bytes"`
	MaxEventBytes         int                       `toml:"max_event_bytes"`
	MaxHeaderBytes        int                       `toml:"max_header_bytes"`
	MaxOutputBytes        int                       `toml:"max_output_bytes"`
}

func httpMCPServerConfig(name string, entry config.MCPServerConfig) mcp.ServerConfig {
	// An invalid remote entry remains remote. In particular a mixed entry
	// must never fall back to running a local command.
	sc := mcp.ServerConfig{Name: name, Enabled: entry.IsEnabled(), RemoteHTTP: &mcp.RemoteHTTPTrustContract{}}
	fields, valid := entry.RemoteFields()
	for key := range fields {
		if key != strings.ToLower(key) {
			return sc
		}
	}
	if entry.Command != "" || entry.Args != nil || entry.Env != nil || entry.EnvFrom != nil ||
		entry.TimeoutSec != 0 || !valid || (entry.Transport != "" && entry.Transport != "streamable-http") {
		return sc
	}
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(fields); err != nil {
		return sc
	}
	var h httpMCPSettings
	md, err := toml.Decode(buf.String(), &h)
	if err != nil || len(md.Undecoded()) != 0 || h.AllowPlainHTTP == nil ||
		h.MaxRedirectHops == nil || h.MaxReconnectAttempts == nil ||
		h.TimeoutSec < 1 || h.TimeoutSec > 300 || name != strings.TrimSpace(name) {
		return sc
	}
	sc.TimeoutSec = h.TimeoutSec
	sc.RemoteHTTP = &mcp.RemoteHTTPTrustContract{
		ServerName: name, Endpoint: h.URL, AllowedOrigins: h.AllowedOrigins, AllowedAddressClasses: h.AllowedAddressClasses,
		AllowPlainHTTP: *h.AllowPlainHTTP, RedirectMode: h.Redirects, MaxRedirectHops: *h.MaxRedirectHops,
		ProxyMode: h.Proxy, TLSMode: h.TLS, CompressionMode: h.Compression,
		CredentialMode: h.Credential, CredentialEnv: h.CredentialEnv, ApprovalScope: h.Approval,
		Timeout: time.Duration(h.TimeoutSec) * time.Second, ReconnectMode: h.Reconnect, MaxReconnectAttempts: *h.MaxReconnectAttempts,
		Limits: mcp.RemoteResourceLimits{MaxResponseBytes: h.MaxResponseBytes, MaxEventBytes: h.MaxEventBytes,
			MaxHeaderBytes: h.MaxHeaderBytes, MaxOutputBytes: h.MaxOutputBytes},
	}
	return sc
}
