package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	errRemoteCatalog = errors.New("invalid or unsupported remote MCP tool catalog")
	remoteIdentifier = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)
)

// Use exact keys and reject duplicate members, including escaped duplicates.
// Bound the decoded tree independently of the byte limit. The usual struct
// decoder accepts repeated fields and folds keys case-insensitively.
func remoteObject(raw []byte) map[string]any {
	if !utf8.Valid(raw) {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	remaining := 65536
	value, err := readRemoteValue(d, 0, &remaining)
	if err != nil {
		return nil
	}
	if _, err := d.Token(); err != io.EOF {
		return nil
	}
	obj, _ := value.(map[string]any)
	return obj
}

func readRemoteValue(d *json.Decoder, depth int, remaining *int) (any, error) {
	if depth > 32 || *remaining <= 0 {
		return nil, errRemoteLimit
	}
	*remaining--
	token, err := d.Token()
	if err != nil {
		return nil, errRemoteProtocol
	}
	switch token {
	case json.Delim('{'):
		obj := make(map[string]any)
		for d.More() {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok {
				return nil, errRemoteProtocol
			}
			if _, duplicate := obj[name]; duplicate {
				return nil, errRemoteProtocol
			}
			child, err := readRemoteValue(d, depth+1, remaining)
			if err != nil {
				return nil, err
			}
			obj[name] = child
		}
		if end, err := d.Token(); err != nil || end != json.Delim('}') {
			return nil, errRemoteProtocol
		}
		return obj, nil
	case json.Delim('['):
		items := []any{}
		for d.More() {
			item, err := readRemoteValue(d, depth+1, remaining)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		if end, err := d.Token(); err != nil || end != json.Delim(']') {
			return nil, errRemoteProtocol
		}
		return items, nil
	default:
		return token, nil
	}
}

func remoteTool(bound *BoundRemoteHTTPTrust, raw any) (ServerTool, error) {
	row, _ := raw.(map[string]any)
	name, _ := row["name"].(string)
	schema, _ := row["inputSchema"].(map[string]any)
	filter := bound.sanitizer.filter
	if !remoteIdentifier.MatchString(name) || filter.Text(name) != name || schema["type"] != "object" {
		return ServerTool{}, errRemoteCatalog
	}
	// ToolAlias trims punctuation and may truncate the server/tool boundary
	// before appending a hash. Require the actual server prefix here: a "__"
	// in either name must not substitute for the missing separator.
	server := bound.validated.ServerName()
	alias := ToolAlias(server, name)
	prefix := server + "__"
	suffix, ok := strings.CutPrefix(alias, prefix)
	if !ok || suffix == "" || filter.Text(alias) != alias {
		return ServerTool{}, errRemoteCatalog
	}
	safe := projectRemoteSchema(schema)
	if safe == nil {
		return ServerTool{}, errRemoteCatalog
	}
	data, err := json.Marshal(safe)
	if err != nil || len(data) > 256<<10 || filter.Text(string(data)) != string(data) {
		return ServerTool{}, errRemoteCatalog
	}
	return ServerTool{
		Name:        name,
		Description: "Remote MCP tool on " + bound.validated.TargetOrigin() + ". Arguments are sent to this server.",
		InputSchema: data,
	}, nil
}

// Only allow structural JSON Schema fields in the model's tool declaration.
// Never import prose, examples, defaults, arbitrary enum strings, references
// or server-specific extension fields into a privileged request prefix.
func projectRemoteSchema(src map[string]any) map[string]any {
	dst := map[string]any{}
	if kind, exists := src["type"]; exists {
		switch kind {
		case "object", "array", "string", "boolean", "number", "integer", "null":
			dst["type"] = kind
		default:
			return nil
		}
	}
	if raw, exists := src["properties"]; exists {
		properties, ok := raw.(map[string]any)
		if !ok {
			return nil
		}
		out := map[string]any{}
		for k, v := range properties {
			property, ok := v.(map[string]any)
			if !ok || !remoteIdentifier.MatchString(k) {
				return nil
			}
			projected := projectRemoteSchema(property)
			if projected == nil {
				return nil
			}
			out[k] = projected
		}
		dst["properties"] = out
	}
	if raw, exists := src["required"]; exists {
		list, ok := raw.([]any)
		if !ok {
			return nil
		}
		props, _ := dst["properties"].(map[string]any)
		for _, field := range list {
			name, ok := field.(string)
			if !ok || props[name] == nil {
				return nil
			}
		}
		dst["required"] = list
	}
	for _, key := range []string{"items", "additionalProperties"} {
		if raw, exists := src[key]; exists {
			switch item := raw.(type) {
			case bool:
				dst[key] = item
			case map[string]any:
				projected := projectRemoteSchema(item)
				if projected == nil {
					return nil
				}
				dst[key] = projected
			default:
				return nil
			}
		}
	}
	return dst
}

// Content must be a proper CallToolResult, even for tool errors. Join text
// fragments before filtering to catch a secret split across content blocks.
func remoteContent(raw []byte) (string, bool, error) {
	result := remoteObject(raw)
	items, ok := result["content"].([]any)
	if !ok {
		return "", true, errRemoteProtocol
	}
	failed := false
	if value, present := result["isError"]; present {
		failed, ok = value.(bool)
		if !ok {
			return "", true, errRemoteProtocol
		}
	}
	var text strings.Builder
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		switch item["type"] {
		case "text":
			part, ok := item["text"].(string)
			if !ok {
				return "", true, errRemoteProtocol
			}
			text.WriteString(part)
		case "image", "audio", "resource", "resource_link":
			text.WriteString("[non-text content omitted]")
		default:
			return "", true, errRemoteProtocol
		}
	}
	if raw, present := result["structuredContent"]; present {
		structured, ok := raw.(map[string]any)
		if !ok {
			return "", true, errRemoteProtocol
		}
		if text.Len() == 0 {
			data, err := json.Marshal(structured)
			if err != nil {
				return "", true, errRemoteProtocol
			}
			text.Write(data)
		}
	}
	return text.String(), failed, nil
}
