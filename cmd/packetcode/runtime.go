package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/app"
	"github.com/packetcode/packetcode/internal/computers"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/cost"
	"github.com/packetcode/packetcode/internal/discover"
	"github.com/packetcode/packetcode/internal/hooks"
	"github.com/packetcode/packetcode/internal/mcp"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/sandbox"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/skills"
	"github.com/packetcode/packetcode/internal/toolout"
	"github.com/packetcode/packetcode/internal/tools"
)

// packetRuntimeConfig describes the terminal-independent part of a PacketCode
// session. Frontends still own their presentation and protocol-specific
// behavior; this type owns the provider, persisted session, native tools, MCP
// fleet, hooks, and agent configuration they have in common.
type packetRuntimeConfig struct {
	Config *config.Config
	Root   string

	ProviderOverride string
	ModelOverride    string
	DefaultProvider  string
	DefaultModel     string
	ResumeID         string
	ContinueLast     bool
	PermissionPolicy *permissions.Policy

	SessionsDir string
	BackupsDir  string

	// RegisterAllProviders is used by the TUI because it supports hot provider
	// switching. Single-session frontends register only their selected provider.
	RegisterAllProviders bool
	LMStudioProbe        lmStudioProbe
	EnableCostTracker    bool
	CostTallyPath        string

	Backend           computers.RuntimeBackend
	ComputerID        string
	WorkspaceIdentity string

	// MCPServersSet distinguishes an explicitly empty client-owned fleet from
	// an omitted fleet, which inherits the configured PacketCode servers.
	MCPServers      []mcp.ServerConfig
	MCPServersSet   bool
	MCPClientName   string
	FailOnMCPError  bool
	MCPStartupLimit time.Duration
	DeferMCPTools   bool

	SystemPrompt       string
	SystemPromptSuffix string
	DisableHooks       bool
	Diagnostics        io.Writer
	DiagnosticPrefix   string

	// BeforeMCP lets a frontend add tools that must win name collisions before
	// MCP adapters are registered. The TUI uses it for background-agent tools.
	BeforeMCP func(*packetRuntime) error
}

type packetRuntime struct {
	Config       *config.Config
	Root         string
	Provider     string
	Model        string
	SessionID    string
	Resumed      bool
	Registry     *provider.Registry
	Tools        *tools.Registry
	Sessions     *session.Manager
	Backups      *session.BackupManager
	Skills       *skills.Registry
	Policy       *permissions.Policy
	Hooks        *hooks.Runner
	MCP          *mcp.Manager
	MCPReports   []mcp.StartupReport
	CostTracker  *cost.Tracker
	Factories    app.FactoryMap
	SystemPrompt string
	// ToolOutput spills oversized tool results so the model gets a bounded
	// excerpt plus a handle instead of silent truncation. Nil when the store
	// could not be opened, which every consumer treats as "no spilling".
	ToolOutput *toolout.Store

	closeMu      sync.Mutex
	closed       bool
	cleanups     []func() error
	mcpToolsOnce sync.Once
}

func buildPacketRuntime(ctx context.Context, opts packetRuntimeConfig) (_ *packetRuntime, err error) {
	if opts.Config == nil {
		return nil, fmt.Errorf("runtime: missing config")
	}
	if opts.Root == "" {
		return nil, fmt.Errorf("runtime: missing working directory")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Diagnostics == nil {
		opts.Diagnostics = io.Discard
	}

	configureProviderResilience(opts.Config)
	profile, err := sandbox.Parse(opts.Config.Sandbox.Profile)
	if err != nil {
		return nil, err
	}
	if err := profile.Check(); err != nil {
		return nil, fmt.Errorf("shell sandbox %s unavailable: %w", profile, err)
	}

	rt := &packetRuntime{
		Config:    opts.Config,
		Root:      opts.Root,
		Registry:  provider.NewRegistry(),
		Tools:     tools.NewRegistry(),
		Sessions:  session.NewManager(opts.SessionsDir),
		Policy:    opts.PermissionPolicy,
		Factories: providerFactoriesFromConfig(opts.Config),
	}
	defer func() {
		if err != nil {
			_ = rt.Close()
		}
	}()
	if rt.Policy == nil {
		rt.Policy, err = permissions.FromConfig(opts.Config)
		if err != nil {
			return nil, fmt.Errorf("permissions: %w", err)
		}
	}
	if rt.Policy == nil {
		rt.Policy = permissions.DefaultPolicy()
	}

	// Apply each layer as a pair. A model pin only carries forward when
	// its provider does, including ACP overrides and older saved sessions.
	activeProvider, activeModel := strings.TrimSpace(opts.Config.Default.Provider), strings.TrimSpace(opts.Config.Default.Model)
	selectPair := func(slug, model string) {
		slug, model = strings.TrimSpace(slug), strings.TrimSpace(model)
		if slug != "" && slug != activeProvider {
			activeProvider, activeModel = slug, ""
		}
		if model != "" {
			activeModel = model
		}
	}
	selectPair(opts.DefaultProvider, opts.DefaultModel)
	workspace := session.Workspace{ComputerID: opts.ComputerID, WorkingDir: opts.Root, WorkspaceIdentity: opts.WorkspaceIdentity}
	var resumed *session.Session
	if opts.ContinueLast {
		if opts.ResumeID != "" {
			return nil, errors.New("choose either --continue or --resume ID")
		}
		resumed, err = rt.Sessions.Continue(workspace)
		if err != nil {
			return nil, fmt.Errorf("continue: %w", err)
		}
	} else if opts.ResumeID != "" {
		resolvedID, resolveErr := rt.Sessions.ResolveChatID(opts.ResumeID)
		if resolveErr != nil {
			return nil, fmt.Errorf("resume %s: %w", opts.ResumeID, resolveErr)
		}
		resumed, err = rt.Sessions.LoadChat(resolvedID, workspace, nil)
		if err != nil {
			return nil, fmt.Errorf("resume %s: %w", opts.ResumeID, err)
		}
	}
	if resumed != nil {
		selectPair(resumed.Provider, resumed.Model)
		rt.Resumed = true
	}
	selectPair(opts.ProviderOverride, opts.ModelOverride)
	if activeProvider == "sugar" && !opts.Config.SugarIsEnabled() && !opts.Config.SugarUsesCustomProvider() {
		return nil, fmt.Errorf("the Sugar integration is disabled; enable [sugar].enabled or set PACKETCODE_SUGAR_ENABLED=true")
	}
	if activeProvider == "" {
		return nil, fmt.Errorf("no default provider is configured; configure PacketCode before creating a session")
	}
	var local *discover.LMStudioProvider
	if opts.RegisterAllProviders || activeProvider == discover.LMStudioSlug {
		var probeErr error
		local, probeErr = registerLMStudio(ctx, opts.Config, rt.Factories, opts.LMStudioProbe)
		if probeErr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if activeProvider == discover.LMStudioSlug {
				return nil, fmt.Errorf("LM Studio discovery: %w", probeErr)
			}
			fmt.Fprintf(opts.Diagnostics, "%sLM Studio discovery: %v\n", opts.DiagnosticPrefix, probeErr)
		}
	}
	// Checked before the model fallback: reading a default model for a
	// provider that does not exist yields "", and the resulting "no model is
	// configured" error blames the wrong thing.
	if _, ok := rt.Factories[activeProvider]; !ok {
		if activeProvider == discover.LMStudioSlug {
			return nil, errors.New("LM Studio requires [discovery] lmstudio = true and a loaded model, or an explicit OpenAI-compatible provider")
		}
		if opts.RegisterAllProviders {
			return nil, fmt.Errorf("active provider %q is not configured; run packetcode without --provider to set one up", activeProvider)
		}
		return nil, fmt.Errorf("provider %q is unknown", activeProvider)
	}
	if activeModel == "" {
		activeModel = providerDefaultModel(opts.Config, activeProvider)
		if activeModel == "" && local != nil && activeProvider == local.Slug() {
			activeModel = local.DefaultModelID()
		}
	}
	discoverOllama := activeModel == "" && activeProvider == "ollama" && opts.RegisterAllProviders
	if activeModel == "" && !discoverOllama {
		return nil, fmt.Errorf("no model is configured for provider %q, pass --model or set [providers.%s].default_model", activeProvider, activeProvider)
	}

	if opts.RegisterAllProviders {
		for slug, factory := range rt.Factories {
			key := opts.Config.GetProviderKey(slug)
			if providerRequiresAPIKey(opts.Config, slug) && key == "" {
				continue
			}
			rt.Registry.Register(factory(key))
		}
	} else {
		factory, ok := rt.Factories[activeProvider]
		if !ok {
			return nil, fmt.Errorf("provider %q is unknown", activeProvider)
		}
		key := opts.Config.GetProviderKey(activeProvider)
		if providerRequiresAPIKey(opts.Config, activeProvider) && key == "" {
			return nil, fmt.Errorf("provider %q is not configured with an API key", activeProvider)
		}
		rt.Registry.Register(factory(key))
	}
	if local != nil {
		rt.Registry.SetCachedModels(local.Slug(), local.Models())
	}
	if _, ok := rt.Registry.Get(activeProvider); !ok {
		return nil, fmt.Errorf("active provider %q is not configured; run packetcode without --provider to set one up", activeProvider)
	}
	if discoverOllama {
		// Only the interactive UI can choose an installed Ollama model.
		// Headless callers must still name or configure one explicitly.
		lookup, cancel := context.WithTimeout(ctx, 10*time.Second)
		models, listErr := rt.Registry.RefreshModels(lookup, activeProvider)
		cancel()
		if listErr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("could not list Ollama models, check the configured server or pass --model")
		}
		if len(models) == 0 || strings.TrimSpace(models[0].ID) == "" {
			return nil, fmt.Errorf("no installed Ollama models, pull a model or pass --model")
		}
		activeModel = models[0].ID
	}
	if err = rt.Registry.SetActive(activeProvider, activeModel); err != nil {
		return nil, err
	}
	rt.Provider, rt.Model = activeProvider, activeModel

	if resumed == nil {
		created, createErr := rt.Sessions.NewForWorkspace(activeProvider, activeModel, workspace)
		if createErr != nil {
			return nil, fmt.Errorf("create session: %w", createErr)
		}
		rt.SessionID = created.ID
	} else {
		rt.SessionID = resumed.ID
	}

	rt.Backups = session.NewBackupManager(opts.BackupsDir, rt.SessionID)
	rt.Backups.SetByteLimit(opts.Config.Behavior.BackupMaxBytes)
	// Undo cannot reach a previous run's backups, so they are dead weight on
	// disk. Reclaim the stale ones once per start, before anything writes new
	// ones, and never touch the tree this session is about to use.
	session.PruneBackups(opts.BackupsDir, rt.SessionID, backupRetention(opts.Config.Behavior))
	rt.Skills = skills.Load(opts.Root)
	// Spilled tool output is per-session state, like the todo store: a
	// background job must not be able to read or evict what the foreground
	// session captured. A store that fails to open is left nil, which the
	// agent and the tool both treat as "no spilling" rather than an error --
	// losing the remainder of a large result is not a reason to refuse to
	// start.
	if store, storeErr := toolout.OpenDefault(toolout.Options{}); storeErr != nil {
		fmt.Fprintf(opts.Diagnostics, "%stool output store unavailable: %v\n", opts.DiagnosticPrefix, storeErr)
	} else {
		rt.ToolOutput = store
		rt.AddCleanup(store.Close)
	}
	registerNativeTools(rt.Tools, opts.Root, opts.Backend, rt.Backups, rt.Skills,
		opts.Config.Behavior.PostEditDiagnosticsDisabled, rt.ToolOutput)
	rt.Tools.Register(doctorBuilder().NewTool(opts.Config))
	if profile.Enabled() {
		raw, _ := rt.Tools.Get("execute_command")
		shell, ok := raw.(*tools.ExecuteCommandTool)
		if !ok {
			return nil, errors.New("cannot apply shell sandbox to this workspace")
		}
		shell.WithSandbox(profile)
		fmt.Fprintf(opts.Diagnostics, "%s%s. Native tools, hooks, MCP and other processes are outside this profile.\n", opts.DiagnosticPrefix, shell.SandboxNotice())
	}
	if key := opts.Config.BraveSearchAPIKey(); key != "" {
		rt.Tools.Register(tools.NewWebSearchTool(key, opts.Config.OutputFilter()))
	}
	tools.SetShellOutputFilter(rt.Tools, opts.Config.OutputFilter())
	if opts.Backend == nil {
		rt.Tools.Register(tools.NewRepoMapTool(opts.Root, opts.Config.OutputFilter()))
		tools.RegisterLanguageTools(rt.Tools, opts.Root, opts.Config.Behavior.AutoLSP && !opts.Config.Behavior.PostEditDiagnosticsDisabled, opts.Config.OutputFilter())
	}
	if !opts.DisableHooks && opts.Backend == nil {
		rt.Hooks = hooks.NewWithFilter(opts.Config.HookSettings(), opts.Root, opts.Config.OutputFilter())
	}

	if opts.EnableCostTracker {
		if opts.CostTallyPath == "" {
			opts.CostTallyPath, err = config.CostTallyPath()
			if err != nil {
				return nil, err
			}
		}
		rt.CostTracker, err = cost.NewTracker(opts.CostTallyPath, func(slug, modelID string) (float64, float64) {
			if p, ok := rt.Registry.Get(slug); ok {
				return p.Pricing(modelID)
			}
			return 0, 0
		})
		if err != nil {
			return nil, err
		}
		rt.CostTracker.SetCacheRates(func(slug, modelID string) (float64, float64) {
			if p, ok := rt.Registry.Get(slug); ok {
				return provider.CacheMultipliersFor(p, modelID)
			}
			return provider.CacheReadMultiplier, provider.CacheWriteMultiplier
		})
	}

	if opts.BeforeMCP != nil {
		if err = opts.BeforeMCP(rt); err != nil {
			return nil, err
		}
	}
	if err = rt.startMCP(ctx, opts); err != nil {
		return nil, err
	}

	rt.SystemPrompt = opts.SystemPrompt
	if block := rt.Skills.IndexBlock(); block != "" {
		rt.SystemPrompt += "\n\n" + block
	}
	rt.SystemPrompt += opts.SystemPromptSuffix
	for _, skillErr := range rt.Skills.Errors() {
		fmt.Fprintf(opts.Diagnostics, "%sskill %s\n", opts.DiagnosticPrefix, skillErr)
	}
	for _, warning := range rt.Skills.Warnings() {
		fmt.Fprintf(opts.Diagnostics, "%sskill %s\n", opts.DiagnosticPrefix, warning)
	}
	return rt, nil
}

func configureProviderResilience(cfg *config.Config) {
	retryAttempts := cfg.Behavior.ProviderMaxRetries
	if retryAttempts <= 0 {
		retryAttempts = 3
	}
	provider.SetConfiguredRetry(provider.RetryConfigForAttempts(retryAttempts))
	stall := cfg.Behavior.ProviderStallTimeout
	if stall <= 0 {
		stall = 60
	}
	provider.SetConfiguredStallTimeout(time.Duration(stall) * time.Second)
}

func registerNativeTools(reg *tools.Registry, root string, backend computers.RuntimeBackend, backups *session.BackupManager, skillRegistry *skills.Registry, noPostEditDiagnostics bool, toolOutput *toolout.Store) {
	reg.Register(tools.NewTodoWriteTool(tools.NewTodoStore()))
	reg.Register(tools.NewReadToolOutputTool(toolOutput))
	reg.Register(tools.NewSkillTool(skillRegistry))
	reg.Register(tools.NewFetchTool())
	if backend != nil {
		reg.Register(tools.NewReadFileToolWithBackend(backend))
		reg.Register(tools.NewSearchCodebaseToolWithBackend(backend))
		reg.Register(tools.NewListDirectoryToolWithBackend(backend))
		reg.Register(tools.NewExecuteCommandToolWithBackend(backend))
		remoteWrite := tools.NewWriteFileToolWithBackend(backend)
		remoteWrite.DiagnosticsDisabled = noPostEditDiagnostics
		remotePatch := tools.NewPatchFileToolWithBackend(backend)
		remotePatch.DiagnosticsDisabled = noPostEditDiagnostics
		reg.Register(remoteWrite)
		reg.Register(remotePatch)
		return
	}
	reg.Register(tools.NewReadFileTool(root, backups))
	reg.Register(tools.NewSearchCodebaseTool(root))
	reg.Register(tools.NewListDirectoryTool(root))
	reg.Register(tools.NewListSymbolsTool(root))
	reg.Register(tools.NewFindDefinitionTool(root))
	reg.Register(tools.NewFindReferencesTool(root))
	reg.Register(tools.NewGetDiagnosticsTool(root))
	reg.Register(tools.NewExecuteCommandTool(root))
	write := tools.NewWriteFileTool(root, backups)
	write.DiagnosticsDisabled = noPostEditDiagnostics
	patch := tools.NewPatchFileTool(root, backups)
	patch.DiagnosticsDisabled = noPostEditDiagnostics
	reg.Register(write)
	reg.Register(patch)
}

func (rt *packetRuntime) startMCP(ctx context.Context, opts packetRuntimeConfig) error {
	servers := opts.MCPServers
	if !opts.MCPServersSet {
		servers = mcpServerConfigsFrom(opts.Config)
	}
	clientName := opts.MCPClientName
	if clientName == "" {
		clientName = "packetcode"
	}
	logDir, _ := config.HomeDir()
	rt.MCP = mcp.NewManager(mcp.Config{
		Servers: servers, LogDir: logDir,
		ClientInfo: mcp.ClientInfo{Name: clientName, Version: welcomeVersion()},
	})
	limit := opts.MCPStartupLimit
	if limit <= 0 {
		limit = 30 * time.Second
	}
	startupCtx, cancel := context.WithTimeout(ctx, limit)
	rt.MCPReports = rt.MCP.Start(startupCtx)
	cancel()
	rt.AddCleanup(func() error { return rt.MCP.Shutdown(2 * time.Second) })
	for _, report := range rt.MCPReports {
		if report.Status != "running" && opts.FailOnMCPError {
			return fmt.Errorf("MCP server %q failed to start: %s", report.Name, report.Err)
		}
	}
	if !opts.DeferMCPTools {
		rt.RegisterMCPTools(opts.Diagnostics, opts.DiagnosticPrefix)
	}
	return nil
}

func (rt *packetRuntime) RegisterMCPTools(diagnostics io.Writer, prefix string) {
	if rt == nil || rt.MCP == nil {
		return
	}
	if diagnostics == nil {
		diagnostics = io.Discard
	}
	rt.mcpToolsOnce.Do(func() {
		for _, report := range mcp.RegisterTools(rt.Tools, rt.MCP.Clients()) {
			if report.Status == "skipped" {
				fmt.Fprintf(diagnostics, "%smcp %s.%s skipped alias %s: %s\n", prefix, report.Server, report.Tool, report.Alias, report.Err)
			}
		}
	})
}

func (rt *packetRuntime) NewAgent(approver agent.Approver) *agent.Agent {
	return agent.New(agent.Config{
		AutoCompactThreshold: rt.Config.Behavior.AutoCompactThreshold,
		LoopDetection: agent.LoopDetectionSettings(
			rt.Config.Behavior.LoopDetectionDisabled,
			rt.Config.Behavior.LoopDetectionWindow,
			rt.Config.Behavior.LoopDetectionThreshold),
		Registry:      rt.Registry,
		Tools:         rt.Tools,
		Session:       rt.Sessions,
		CostTracker:   rt.CostTracker,
		Approver:      approver,
		Policy:        rt.Policy,
		SystemPrompt:  rt.SystemPrompt,
		Hooks:         rt.Hooks,
		SugarCache:    packetcodeSugarCacheConfig(rt.Config),
		ConduitShadow: packetcodeConduitShadowConfig(rt.Config),
		ToolOutput:    rt.toolOutputStore(),
	})
}

// toolOutputStore returns the spill store as the agent's interface, or a nil
// interface when there is none. Returning the typed nil pointer directly
// would give the agent a non-nil interface holding a nil pointer, which is
// the classic way a "no store configured" check silently stops working.
func (rt *packetRuntime) toolOutputStore() agent.ToolOutputStore {
	if rt == nil || rt.ToolOutput == nil {
		return nil
	}
	return rt.ToolOutput
}

func (rt *packetRuntime) CurrentSession() *session.Session {
	if rt == nil || rt.Sessions == nil {
		return nil
	}
	return rt.Sessions.Current()
}

func (rt *packetRuntime) AddCleanup(fn func() error) {
	if rt == nil || fn == nil {
		return
	}
	rt.closeMu.Lock()
	defer rt.closeMu.Unlock()
	if !rt.closed {
		rt.cleanups = append(rt.cleanups, fn)
	}
}

func (rt *packetRuntime) Close() error {
	if rt == nil {
		return nil
	}
	rt.closeMu.Lock()
	if rt.closed {
		rt.closeMu.Unlock()
		return nil
	}
	rt.closed = true
	cleanups := append([]func() error(nil), rt.cleanups...)
	rt.cleanups = nil
	rt.closeMu.Unlock()
	var errs []error
	for i := len(cleanups) - 1; i >= 0; i-- {
		if err := cleanups[i](); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// backupRetention resolves the configured backup window into a duration.
//
// Zero or negative days selects the built-in default, which is how every
// other [behavior] cap reads a nonsensical value, and the explicit disable
// switch is what turns pruning off. That split matches
// loop_detection_disabled and post_edit_diagnostics_disabled rather than
// overloading the sign of a count.
func backupRetention(b config.BehaviorConfig) time.Duration {
	if b.BackupPruneDisabled {
		return 0
	}
	if b.BackupRetentionDays <= 0 {
		return session.DefaultBackupMaxAge
	}
	return time.Duration(b.BackupRetentionDays) * 24 * time.Hour
}
