package config

import (
	"os"
	"strings"

	"github.com/packetcode/packetcode/internal/redact"
)

// OutputFilter takes a snapshot before starting commands or workers. Include
// shadowed keys as well: a child process can still echo an inherited value.
// Never retain the entire environment or read an external auth store here.
func (c *Config) OutputFilter() *redact.Filter {
	// Include the normalized credential as well as any original value with
	// whitespace inherited from the process or a quoted dotenv entry.
	keys := []string{c.BraveSearchAPIKey()}
	for _, pair := range os.Environ() {
		name, value, _ := strings.Cut(pair, "=")
		if redact.SensitiveField(name) {
			keys = append(keys, value)
		}
	}
	if c != nil {
		for _, name := range c.dotEnv.Names() {
			if redact.SensitiveField(name) {
				value, _, _ := c.dotEnv.Lookup(name)
				keys = append(keys, value)
			}
		}
		// A remote credential can have an arbitrary environment name that
		// the generic key-name detector cannot recognize.
		for _, server := range c.MCP {
			fields, _ := server.RemoteFields()
			if name, ok := fields["credential_env"].(string); ok && name != "" {
				keys = append(keys, os.Getenv(strings.TrimSpace(name)))
			}
		}
		for slug, pc := range c.Providers {
			keys = append(keys, pc.APIKey, c.GetProviderKey(slug))
			for name, value := range pc.Headers {
				keys = append(keys, redact.HeaderValue(name, value))
			}
		}
	}
	return redact.New(keys...)
}
