package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"

	"github.com/packetcode/packetcode/internal/computers"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

type languageLocation struct {
	URI                  protocol.DocumentURI
	Range                protocol.Range
	TargetURI            protocol.DocumentURI
	TargetSelectionRange protocol.Range
}

// LSP servers can return dependency paths and generated files. Filter all
// results, including SymbolInformation nested locations, before display.
func languageResultPath(backend *computers.LocalBackend, uri protocol.DocumentURI) string {
	path, err := uri.Path()
	if err != nil || !filepath.IsAbs(path) {
		return ""
	}
	canonical, err := resolveCodeIntelPath(context.Background(), backend, path)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(backend.Root(), canonical)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	return filepath.ToSlash(rel)
}

func (t *LanguageTool) render(root, path string, spec languageServer, p languageQuery, raw json.RawMessage) ToolResult {
	limit := boundedInt(p.MaxResults, defaultDiagnosticLimit, maxDiagnosticLimit)
	backend, err := computers.NewLocalBackend(root)
	if err != nil {
		return unavailableLanguageResult()
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return unavailableLanguageResult()
	}
	display := filepath.ToSlash(rel)
	var b strings.Builder
	count := 0
	truncated := false
	clipped := false
	add := func(name string, pos protocol.Position, message string) {
		if name == "" || truncated {
			return
		}
		clean := t.filter.Text(terminaltext.Clean(name))
		msg := strings.Join(strings.Fields(t.filter.Text(terminaltext.Clean(message))), " ")
		if utf8.RuneCountInString(msg) > 512 {
			msg = truncateRunes(msg, 512) + "…"
			clipped = true
		}
		line := fmt.Sprintf("%s:%d:%d %s\n", clean, uint64(pos.Line)+1, uint64(pos.Character)+1, msg)
		if count >= limit || b.Len()+len(line) > maxCodeIntelOutput-256 {
			truncated = true
			return
		}
		count++
		b.WriteString(line)
	}
	meta := map[string]any{"engine": "lsp", "server": spec.name, "available": true}
	switch p.Action {
	case "diagnostics":
		var reports []protocol.Diagnostic
		if json.Unmarshal(raw, &reports) != nil || reports == nil {
			return unavailableLanguageResult()
		}
		for _, d := range reports {
			if truncated {
				break
			}
			label := "diagnostic"
			switch d.Severity {
			case protocol.SeverityError:
				label = "error"
			case protocol.SeverityWarning:
				label = "warning"
			case protocol.SeverityInformation:
				label = "info"
			case protocol.SeverityHint:
				label = "hint"
			}
			if strings.TrimSpace(d.Message) == "" {
				return unavailableLanguageResult()
			}
			add(display, d.Range.Start, label+"  "+d.Message)
		}
		meta["diagnostic_count"] = count
	case "symbols":
		// Request flat symbols. Also accept DocumentSymbol results from
		// servers that always return hierarchical data.
		var symbols []struct {
			Name           string
			Location       *protocol.Location
			SelectionRange *protocol.Range
			Children       []protocol.DocumentSymbol
		}
		if json.Unmarshal(raw, &symbols) != nil {
			return unavailableLanguageResult()
		}
		var children func([]protocol.DocumentSymbol)
		children = func(items []protocol.DocumentSymbol) {
			for _, item := range items {
				if truncated {
					return
				}
				add(display, item.SelectionRange.Start, item.Name)
				children(item.Children)
			}
		}
		for _, sym := range symbols {
			if truncated {
				break
			}
			if sym.Location != nil {
				add(languageResultPath(backend, sym.Location.URI), sym.Location.Range.Start, sym.Name)
			} else if sym.SelectionRange != nil {
				add(display, sym.SelectionRange.Start, sym.Name)
				children(sym.Children)
			}
		}
	default:
		var locations []languageLocation
		if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
			var one languageLocation
			if json.Unmarshal(raw, &one) != nil {
				return unavailableLanguageResult()
			}
			locations = []languageLocation{one}
		} else if json.Unmarshal(raw, &locations) != nil {
			return unavailableLanguageResult()
		}
		for _, loc := range locations {
			if truncated {
				break
			}
			if loc.TargetURI != "" {
				loc.URI, loc.Range = loc.TargetURI, loc.TargetSelectionRange
			}
			add(languageResultPath(backend, loc.URI), loc.Range.Start, "")
		}
	}
	truncated = truncated || clipped
	meta["truncated"] = truncated
	meta["result_count"] = count
	if count == 0 && !truncated {
		b.WriteString("No matching project entries reported.\n")
	}
	if truncated {
		b.WriteString("... results truncated\n")
	}
	return ToolResult{Content: fmt.Sprintf("LSP %s · %s · untrusted server output\n%s", p.Action, spec.name, strings.TrimSpace(b.String())), Metadata: meta}
}
