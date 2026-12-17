package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/packetcode/packetcode/internal/computers"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/tools"
)

// readOnlyToolNames is the set of tools always available to a background
// job, regardless of allowWrite. spawn_agent is added separately and
// gated by depth — see buildJobToolRegistry.
var readOnlyToolNames = map[string]bool{
	// A background sub-agent is handed the same system prompt, which lists
	// skill and tells it to load one. Leaving it unregistered advertised a
	// tool that was not there. It is safe here on every axis this registry
	// cares about: approval-free and read-only per policy, stateless, and
	// independent of the worktree root, so cloneReadOnlyTool's fallthrough to
	// the source instance is correct.
	//
	// fetch and web_search are deliberately absent. Each requires
	// approval, so policy routes it to jobApprover, which auto-denies every
	// call in a read-only job -- the exact shape of job that would want to
	// read a doc page. A write-enabled job would instead ask the user to
	// eyeball a URL chosen by an agent they are not watching, minutes later
	// and out of context, which is the reflexive-approval failure fetch's own
	// approval comment argues against. It stays out until there is a network
	// policy axis to decide it properly.
	"skill":           true,
	"read_file":       true,
	"search_codebase": true,
	"list_directory":  true,
	"list_symbols":    true,
	"repo_map":        true,
	"find_definition": true,
	"find_references": true,
	"get_diagnostics": true,
}

// destructiveToolNames is the set of tools only available when the job
// was explicitly opted in to writes (--write or allow_write=true). buildJobToolRegistry
// re-instantiates these with the job-local BackupManager and a path-lock
// wrapper for write_file/patch_file.
var destructiveToolNames = map[string]bool{
	"write_file":      true,
	"patch_file":      true,
	"execute_command": true,
}

// buildJobToolRegistry constructs a fresh *tools.Registry tailored to a
// single background job:
//   - Read-only tools are always included, freshly instantiated against
//     the project root so they don't share mutable state with the main
//     registry.
//   - Destructive tools (write_file, patch_file, execute_command) are
//     included only when allowWrite=true. write_file and patch_file are
//     wired to the per-job BackupManager and wrapped with a path-lock to
//     serialise concurrent writes from sibling jobs.
//   - extraTools are appended after the core set. The background spawn
//     integration uses this to add spawn_agent without creating an
//     import cycle (jobs ↔ tools).
//
// parentDepth is informational here; depth-based gating of spawn_agent
// itself happens in the caller (Manager.runJob), which decides whether
// to pass a SpawnAgentTool in extraTools.
func (m *Manager) buildJobToolRegistry(
	parentDepth int,
	allowWrite bool,
	jobID string,
	backups *session.BackupManager,
	extraTools []tools.Tool,
	rootOverride ...string,
) *tools.Registry {
	return m.buildJobToolRegistryForBackend(
		parentDepth, allowWrite, jobID, backups, extraTools, nil, rootOverride...,
	)
}

// buildJobToolRegistryForBackend is the transport-aware worker path. A nil
// backend preserves the historical local constructors. A remote backend is
// owned by exactly one worker and is threaded into every backend-aware core
// tool; local-only code intelligence is deliberately omitted.
func (m *Manager) buildJobToolRegistryForBackend(
	parentDepth int,
	allowWrite bool,
	jobID string,
	backups *session.BackupManager,
	extraTools []tools.Tool,
	backend computers.RuntimeBackend,
	rootOverride ...string,
) *tools.Registry {
	out := tools.NewRegistry()

	// Walk the main registry and emit fresh per-job copies. We don't
	// reuse the source Tool instances so that field-level mutation in one
	// job (e.g. ripgrep path caching) doesn't leak into another.
	src := m.cfg.Tools
	if src == nil {
		// Permitted in tests that wire only extraTools.
		for _, t := range extraTools {
			out.Register(t)
		}
		return out
	}

	root := m.cfg.Root
	if len(rootOverride) > 0 && rootOverride[0] != "" {
		root = rootOverride[0]
	}
	for _, t := range src.All() {
		name := t.Name()
		switch {
		case readOnlyToolNames[name]:
			if cloned := cloneReadOnlyTool(name, root, backend, t); cloned != nil {
				if reader, ok := cloned.(*tools.ReadFileTool); ok && backend == nil && backups != nil {
					reader.Backups = backups
				}
				out.Register(cloned)
			}
		case destructiveToolNames[name]:
			if !allowWrite {
				continue
			}
			if cloned := cloneDestructiveTool(name, root, backups, backend, m, t); cloned != nil {
				out.Register(cloned)
			}
		case name == "todo_write":
			// Wired only through extraTools, where the worker holds the Job
			// and can hand the tool the Job's own store. Cloning here would
			// give the job a list nothing else can see, and sharing the
			// parent's instance would let a background agent rewrite the plan
			// the user is watching in the foreground.
			continue
		case name == "spawn_agent":
			// spawn_agent is wired only through extraTools, where the
			// worker has already applied depth and parent-write gates.
			continue
		default:
			// Unknown and MCP-backed tools are not guaranteed to honor
			// the per-job worktree root. Leave them out until they can
			// advertise workspace-aware cloning.
			continue
		}
	}
	for _, t := range extraTools {
		out.Register(t)
	}
	return out
}

// cloneReadOnlyTool builds a fresh instance of the named read-only tool
// against the supplied project root. Falls back to the source instance
// if the name is unknown (forward compatibility).
func cloneReadOnlyTool(name, root string, backend computers.RuntimeBackend, src tools.Tool) tools.Tool {
	if backend != nil {
		switch name {
		case "read_file":
			return tools.NewReadFileToolWithBackend(backend)
		case "search_codebase":
			return tools.NewSearchCodebaseToolWithBackend(backend)
		case "list_directory":
			return tools.NewListDirectoryToolWithBackend(backend)
		default:
			// Code-intelligence tools still require a local filesystem.
			return nil
		}
	}
	switch name {
	case "read_file":
		return tools.NewReadFileTool(root)
	case "search_codebase":
		return tools.NewSearchCodebaseTool(root)
	case "list_directory":
		return tools.NewListDirectoryTool(root)
	case "list_symbols":
		return tools.NewListSymbolsTool(root)
	case "repo_map":
		if source, ok := src.(*tools.RepoMapTool); ok {
			return tools.NewRepoMapTool(root, source.Filter)
		}
		return nil
	case "find_definition":
		return tools.NewFindDefinitionTool(root)
	case "find_references":
		return tools.NewFindReferencesTool(root)
	case "get_diagnostics":
		return tools.NewGetDiagnosticsTool(root)
	}
	return src
}

// cloneDestructiveTool builds a fresh instance of the named destructive
// tool, wired to the per-job BackupManager. write_file/patch_file are
// further wrapped in pathLockTool so concurrent jobs writing to the same
// absolute path serialise via Manager.acquirePathLock.
func cloneDestructiveTool(name, root string, backups *session.BackupManager, backend computers.RuntimeBackend, m *Manager, src tools.Tool) tools.Tool {
	if name == "execute_command" {
		parent, ok := src.(*tools.ExecuteCommandTool)
		if !ok {
			return nil
		}
		if backend != nil {
			return tools.NewExecuteCommandToolWithBackend(backend).WithSandbox(parent.SandboxProfile())
		}
		return tools.NewExecuteCommandTool(root).WithSandbox(parent.SandboxProfile())
	}
	if backend != nil {
		switch name {
		case "write_file":
			return &pathLockTool{inner: tools.NewWriteFileToolWithBackend(backend), m: m, root: root, backend: backend, paramKey: "path"}
		case "patch_file":
			return &pathLockTool{inner: tools.NewPatchFileToolWithBackend(backend), m: m, root: root, backend: backend, paramKey: "path"}
		}
		return nil
	}
	switch name {
	case "write_file":
		return &pathLockTool{inner: tools.NewWriteFileTool(root, backups), m: m, root: root, paramKey: "path"}
	case "patch_file":
		return &pathLockTool{inner: tools.NewPatchFileTool(root, backups), m: m, root: root, paramKey: "path"}
	}
	return src
}

// ─────────────────────────────────────────────────────────────────────────
// Path-lock wrapper
// ─────────────────────────────────────────────────────────────────────────

// pathLockTool wraps a tool whose Execute targets a single file path
// (carried in params under paramKey). Before delegating, it acquires the
// per-path mutex on the Manager so concurrent jobs writing to the same
// path serialise. Last write wins; writes are atomic at the filesystem
// layer (write_file uses temp-file-then-rename).
type pathLockTool struct {
	inner    tools.Tool
	m        *Manager
	root     string
	backend  computers.RuntimeBackend
	paramKey string
}

func (p *pathLockTool) Name() string            { return p.inner.Name() }
func (p *pathLockTool) Description() string     { return p.inner.Description() }
func (p *pathLockTool) Schema() json.RawMessage { return p.inner.Schema() }
func (p *pathLockTool) RequiresApproval() bool  { return p.inner.RequiresApproval() }

func (p *pathLockTool) PreviewDiff(path, content string) (string, bool, error) {
	previewer, ok := p.inner.(interface {
		PreviewDiff(string, string) (string, bool, error)
	})
	if !ok {
		return "", false, fmt.Errorf("%s does not support diff previews", p.Name())
	}
	return previewer.PreviewDiff(path, content)
}

func (p *pathLockTool) PreviewPatchDiff(path string, patches []tools.PatchOp) (string, error) {
	previewer, ok := p.inner.(interface {
		PreviewPatchDiff(string, []tools.PatchOp) (string, error)
	})
	if !ok {
		return "", fmt.Errorf("%s does not support patch previews", p.Name())
	}
	return previewer.PreviewPatchDiff(path, patches)
}

func (p *pathLockTool) Execute(ctx context.Context, raw json.RawMessage) (tools.ToolResult, error) {
	abs := p.extractPath(ctx, raw)
	if abs != "" && p.m != nil {
		mu := p.m.acquirePathLock(abs)
		mu.Lock()
		defer mu.Unlock()
	}
	return p.inner.Execute(ctx, raw)
}

// extractPath pulls the "path" param out of the raw arguments and
// resolves it relative to root. Returns "" on parse failure or missing
// path — the inner tool's own validation will then surface the error.
func (p *pathLockTool) extractPath(ctx context.Context, raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ""
	}
	v, ok := obj[p.paramKey]
	if !ok {
		return ""
	}
	s, ok := v.(string)
	if !ok || s == "" {
		return ""
	}
	var abs string
	var err error
	if p.backend != nil {
		abs, err = p.backend.Resolve(ctx, s, true)
		if err == nil {
			abs = p.backend.ComputerID() + "\x00" + abs
		}
	} else {
		abs, err = resolveAbsoluteForLock(p.root, s)
	}
	if err != nil {
		return ""
	}
	return abs
}

// pathLockMap is a small alias documenting the shared lock map's intent.
type pathLockMap map[string]*sync.Mutex
