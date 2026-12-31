// Package app is the top-level Bubble Tea model. It orchestrates the
// composed UI components and translates their messages into agent and
// session actions.
//
// The flow is straightforward:
//  1. User types in the input bar → Enter → SubmitMsg.
//  2. App runs agent.Run(), which returns a channel of AgentEvent.
//  3. A goroutine forwards each AgentEvent to the Bubble Tea program
//     via Send(). Update() routes them to the conversation pane.
//  4. When the agent needs approval, the uiApprover bridge posts the
//     pending request, App raises the approval modal, the user hits y/n,
//     and the decision is sent back to the agent.
package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/packetcode/packetcode/internal/ui/terminaltext"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/cost"
	"github.com/packetcode/packetcode/internal/hooks"
	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/mcp"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/skills"
	"github.com/packetcode/packetcode/internal/statusline"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/components/agentview"
	"github.com/packetcode/packetcode/internal/ui/components/approval"
	"github.com/packetcode/packetcode/internal/ui/components/autocomplete"
	"github.com/packetcode/packetcode/internal/ui/components/conversation"
	"github.com/packetcode/packetcode/internal/ui/components/input"
	jobs_ui "github.com/packetcode/packetcode/internal/ui/components/jobs"
	"github.com/packetcode/packetcode/internal/ui/components/picker"
	"github.com/packetcode/packetcode/internal/ui/components/prompt"
	"github.com/packetcode/packetcode/internal/ui/components/spinner"
	"github.com/packetcode/packetcode/internal/ui/components/topbar"
	"github.com/packetcode/packetcode/internal/ui/components/workflowview"
	"github.com/packetcode/packetcode/internal/ui/layout"
	"github.com/packetcode/packetcode/internal/workflow"
)

// agentEventMsg wraps a single agent.AgentEvent so we can route it
// through the Bubble Tea Update loop.
type agentEventMsg struct{ ev agent.AgentEvent }

// agentDoneMsg signals the agent's event channel has closed.
type agentDoneMsg struct{}

// approvalPendingMsg is pushed when an agent queues an approval request.
type approvalPendingMsg struct{}

// tickTopbarMsg updates the duration counter in the top bar.
type tickTopbarMsg struct{}

// gitBranchMsg returns an off-thread branch lookup. Git startup can take tens
// of milliseconds on Windows, so it must not run in Bubble Tea's key/event
// loop on every status tick.
type gitBranchMsg struct{ branch string }

// toolOutputFlushMsg fires on a throttle interval while a long-running
// command is streaming. On receipt the App drains the coalesced
// tool-output buffer into the conversation's live region, rebuilding the
// pending tool block at most once per interval rather than once per chunk.
type toolOutputFlushMsg struct{}

// toolOutputThrottle is the minimum interval between live-region rebuilds
// for streamed command output. High-output commands (test suites, builds)
// can emit chunks far faster than a human reads; coalescing to ~10 fps
// keeps the renderer idle without making progress feel laggy.
const toolOutputThrottle = 100 * time.Millisecond

const gitBranchRefreshInterval = 15 * time.Second

type statusLineMsg struct {
	seq    int
	line   string
	err    error
	manual bool
}

type queuedInput struct {
	goal   *goalState
	plan   *planPrompt
	images *agent.ImageTurn
	// Invocation retains only the command line the user typed. Restore this
	// when editing a skill or Markdown command, never the expanded body.
	Invocation string
	// Text is what the model receives. Display is what the transcript shows
	// and what /queue lists; they differ for a skill expansion, where Text is
	// the framed body and Display is the command the user typed.
	Text    string
	Display string
	// Authored marks Text the user did not type, so it is not re-scanned for
	// @-mentions when the turn finally starts. See turnOptions.authored.
	Authored bool
	Attached []string
	// LoopID is the self-paced loop that owns this turn. See turnOptions.
	LoopID       string
	SourceLoopID string // identifies interval iterations too, for removing queued work
	SkillGrant   *skills.Skill
	At           time.Time
	// Only this prompt has already triggered an automatic summary.
	CompactSessionID string
}

// Label is what a human should be shown for this entry. Never Text: for a
// skill expansion that is a framed 64KB document, and a queue listing that
// prints the first hundred characters of it tells the reader nothing about
// which of their queued prompts this is.
func (q queuedInput) Label() string {
	if strings.TrimSpace(q.Display) != "" {
		return q.Display
	}
	return q.Text
}

// jobUpdateMsg is dispatched from the jobs.Manager Subscribe callback
// (which runs in its own goroutine) into the Bubble Tea Update loop via
// tea.Program.Send. The App uses it to refresh the top bar and, on
// terminal transitions, append a system message describing the outcome.
type jobUpdateMsg struct{ Snap jobs.Snapshot }

// workflowUpdateMsg is dispatched from the workflow.Engine Subscribe callback
// (which runs on its own goroutine) into the Bubble Tea Update loop via
// tea.Program.Send. The App uses it to refresh the workflow view and, on
// terminal run transitions, append a system message describing the outcome.
type workflowUpdateMsg struct{ Run workflow.RunSnapshot }

type mcpRestartedMsg struct {
	Name     string
	Report   mcp.StartupReport
	Client   *mcp.Client
	Previous *mcp.Client
	Err      error
}

// Deps bundles everything App needs from main(). main() owns the lifecycle
// of these objects; App just borrows them.
type Deps struct {
	Updater     Updater
	Config      *config.Config
	Registry    *provider.Registry
	Tools       *tools.Registry
	Sessions    *session.Manager
	CostTracker *cost.Tracker
	Jobs        *jobs.Manager
	Workflow    *workflow.Engine
	Backups     *session.BackupManager
	MCP         *mcp.Manager
	// Skills is the resolved registry, shared with the skill tool and the
	// system-prompt index so the three surfaces cannot disagree about what
	// exists. Borrowed, never re-Loaded here: a listing that re-scanned disk
	// would describe a set the running turn never saw.
	Skills            *skills.Registry
	PermissionPolicy  *permissions.Policy
	WorkingDir        string
	RemoteWorkflows   workflow.RemoteSource
	RemoteWorkspace   bool   // true when workspace I/O is provided by a non-local backend
	ComputerID        string // non-empty for a remote Packet Computer session
	WorkspaceIdentity string // immutable endpoint/root binding for remote session resume
	SystemPrompt      string
	Hooks             *hooks.Runner
	Version           string // shown on the welcome splash; e.g. "v1" or "v0.1.0"
	DedicatedTerminal bool   // this launch owns the window and may clear it on resize
	ResumeHydrate     bool   // render the current session transcript at startup
	// AgentFactory lets the host provide an agent built from the same runtime
	// definition used by non-TUI frontends. Optional for tests and embedders
	// that still provide the individual dependencies above.
	AgentFactory func(agent.Approver) *agent.Agent

	// Factories maps provider slug → constructor. Used at runtime when
	// the user sets or updates an API key through the provider picker,
	// so the registry can be re-seeded with a fresh Provider instance
	// carrying the new key. Optional — handlers guard on nil.
	Factories FactoryMap
}

type App struct {
	updates              updateState
	catalogRefreshCancel context.CancelFunc
	images               imageDraft
	reading              *localRead
	instructions         instructionState
	worktreeBusy         bool
	worktreeCancel       context.CancelFunc
	transfer             transferPreview
	reasoningMode        string
	latestLimits         map[[2]string]provider.RateLimitNotice
	warnedMonth          string
	warnedLevel          int
	goal                 *goalState
	side                 *sideQuestion
	fork                 *forkRequest
	deps                 Deps

	// UI components.
	topbar        topbar.Model
	conversation  conversation.Model
	input         input.Model
	approval      approval.Model
	jobsPanel     jobs_ui.Model
	agentView     agentview.Model
	workflowView  workflowview.Model
	picker        picker.Model
	patch         *patchPreview
	review        *reviewRequest
	sourcePlan    *sourcePlan
	activeSource  *tools.SourcePreview
	reviewRuns    map[string]*tools.SourcePreview
	prompt        prompt.Model
	spinner       spinner.Model
	autocomplete  autocomplete.Model
	slashCommands *SlashCommandRegistry

	// Autocomplete entry sets. slashEntries is the canonical "/command"
	// list, stashed so file-mention mode can swap it back out when the
	// user returns to a slash buffer. fileIndex is the lazily-built
	// "@file" list (built once from WorkingDir on the first @-mention).
	// mentionStart/mentionEnd are the byte span of the @token currently under
	// the caret, so accepting completion can replace that token in place.
	slashEntries   []autocomplete.Entry
	fileIndex      []autocomplete.Entry
	fileIndexBuilt bool
	mentionStart   int
	mentionEnd     int
	// agentDispatchFocused separates Agent View list shortcuts from its task
	// composer. Without an explicit focus, printable actions such as p/c/i/x
	// are swallowed by the textarea and Enter closes the workspace instead of
	// opening the selected agent.
	agentDispatchFocused bool

	// Agent + bridge.
	agent         *agent.Agent
	steering      *agent.Steering
	pendingSteers int
	approver      *uiApprover
	// approvalID is the approver envelope the visible modal was raised for,
	// and approvalOrigin says whose work it blocks. Every decision routes
	// through the id: without it, a keypress resolves "whatever is showing",
	// which is a different request the moment a cancelled job's prompt is
	// replaced. 0 means no approval is bound.
	approvalID     uint64
	approvalOrigin approvalOrigin
	// approvalsWaiting counts requests held back while the user types, and
	// lastKey is the last key that did not go to an open approval.
	approvalsWaiting int
	lastKey          time.Time
	permissionPolicy *permissions.Policy
	permissionBase   *permissions.Policy
	preTrustPolicy   *permissions.Policy

	// planMode holds the read-only research mode. When on, the policy is
	// forced to read_only and turns carry a "propose a plan" instruction;
	// planPrevProfile is the profile to restore when plan mode exits.
	planMode        bool
	plan            planState
	planPrevProfile permissions.Profile

	// Prompt history for Up/Down recall in the input bar. promptHistory is
	// the list of submitted inputs (oldest first); historyIdx points at the
	// current recall position (== len means "not navigating, showing the
	// live draft"); historyDraft stashes the in-progress buffer while the
	// user pages back through history so Down can restore it. See history.go.
	promptHistory []string
	historyIdx    int
	historyDraft  string

	// Background-agents manager. Non-nil when deps.Jobs is set. All
	// job-related UI code paths guard on `a.jobs != nil`.
	jobs *jobs.Manager

	// Workflow engine + spec loader. Non-nil when deps.Workflow is set;
	// every /workflows code path guards on `a.workflow != nil`.
	workflow       *workflow.Engine
	workflowLoader *workflow.Loader

	// backups is the session's BackupManager. Non-nil when deps.Backups
	// is set. /undo guards on it.
	backups *session.BackupManager
	marks   turnMarks

	// mcp is the MCP manager. Non-nil when deps.MCP is set. /mcp slash
	// commands guard on it.
	mcp *mcp.Manager

	// contextMgr handles /compact token accounting and summary round-
	// trips. Constructed in New from cfg.Behavior.AutoCompactThreshold.
	contextMgr *agent.ContextManager
	statusLine *statusline.Runner

	// sendMsg is the tea.Program.Send bridge set by the host (main.go)
	// after tea.NewProgram so callbacks originating off the Bubble Tea
	// thread (notably the jobs.Manager Subscribe callback) can deliver
	// messages into Update. Nil-safe: if unset, async updates are
	// silently dropped (sync code paths still work).
	sendMsg func(tea.Msg)

	width       int
	height      int
	showWelcome bool
	streaming   bool

	// Coalesced live tool-output streaming. Chunks (EventToolOutputChunk)
	// land in toolOutputPending keyed by the running call id; a single
	// flush timer (toolOutputFlushScheduled) drains them into the
	// conversation's live region at most once per toolOutputThrottle, so a
	// flood of chunks rebuilds the pending block ~10x/sec instead of per
	// chunk. Single-writer from Update.
	toolOutputCallID         string
	toolOutputPending        strings.Builder
	toolOutputFlushScheduled bool

	// cancelTurn cancels the in-flight agent.Run context for the current
	// streaming turn. Set in startTurn, cleared in agentDoneMsg / on
	// EventError / on Ctrl+C. A non-nil cancelTurn plus streaming==true
	// means "turn is live"; cancelTurn==nil plus streaming==true means
	// "cancel requested, waiting for goroutine drain" — in that window a
	// second Ctrl+C is a no-op (not a quit). Single-writer from Update.
	cancelTurn       context.CancelFunc
	turnProgress     turnProgress
	startedAt        time.Time
	operationLabel   string
	operationStarted time.Time
	queuedInputs     []queuedInput
	parkedInputs     map[string][]queuedInput // manual drafts by inactive session, in memory only
	queuePaused      bool                     // only an explicit /queue resume drains paused prompts
	preflight        *pendingPreflight

	// /loop state. loops holds active loops by id; activeLoopID names the loop
	// that owns the currently-running self-paced turn (so agentDoneMsg can
	// decide whether to re-run the body).
	loops        map[string]*loopState
	loopSeq      int
	activeLoopID string
	// turnFailed records that the current turn ended in an error or a
	// cancellation. A self-paced loop reads it to stop rather than re-run:
	// Ctrl+C could not end a loop, and a 401 became 25 back-to-back retries.
	turnFailed bool
	// activeSkillGrant is the permission widening skills asked for, held only
	// for the turn that invoked it. See skillgrant.go.
	activeSkillGrant   *skillGrant
	skillTurnID        uint64
	lastAgentText      string // accumulated assistant text for the current turn (loop sentinel check)
	activity           turnActivity
	statusSeq          int
	statusLineInFlight int
	statusLineLastRun  time.Time
	lastStatusLineErr  error
	gitBranch          string
	gitBranchLastRun   time.Time
	gitBranchInFlight  bool
	jobSeqSeen         map[string]int64
	jobTerminalSeen    map[string]bool
	jobWorktreeSeen    map[string]bool
	// jobAnnounced holds jobs whose queued line this session printed, so
	// their outcome line need not repeat the target and provider.
	jobAnnounced map[string]bool

	// workflowTerminalSeen dedupes the one-shot "run finished" system
	// message per run id (the engine may fan out several terminal snapshots).
	workflowTerminalSeen map[string]bool

	retryAt             time.Time
	retryReason         string
	keyValidation       *keyValidation
	modelPickerProvider string
	modelPickerSession  bool
	modelOptions        *modelOptions
	ollamaPull          *ollamaPull
	ollamaRemoval       *ollamaRemoval
	catalogSwitch       *catalogSwitch
}

// A timeout is a failure, not evidence that the user cancelled the turn.
func isCancellation(err error) bool {
	return errors.Is(err, context.Canceled)
}

// New constructs the App and registers the active provider/model from
// config. Returns an error if no provider is configured (caller should
// run the setup flow first).
func New(deps Deps) (*App, error) {
	if deps.Registry == nil || deps.Tools == nil || deps.Sessions == nil {
		return nil, fmt.Errorf("app: missing required dependencies")
	}
	if deps.WorkingDir == "" {
		deps.WorkingDir = "."
	}

	policy := deps.PermissionPolicy
	if policy == nil {
		var err error
		policy, err = permissions.ForTUI(deps.Config, deps.RemoteWorkspace, "")
		if err != nil {
			return nil, fmt.Errorf("permissions: %w", err)
		}
	}
	if policy == nil {
		policy = permissions.DefaultPolicy()
	}
	basePolicy := policy
	if policy.Profile() == permissions.ProfileFull && deps.Config != nil {
		cfgCopy := *deps.Config
		cfgCopy.Behavior.TrustMode = false
		if p, err := permissions.ForTUI(&cfgCopy, deps.RemoteWorkspace, ""); err == nil && p != nil {
			basePolicy = p
		}
	}
	approver := newUIApprover()
	approver.SetPermissionPolicy(policy)
	deps.Tools.Register(tools.NewAskUserTool(approver, "", deps.Config.OutputFilter()))

	// Context manager threshold comes from config; fall back to the
	// library default (80%) when no config is wired (tests).
	threshold := 0
	if deps.Config != nil {
		threshold = deps.Config.Behavior.AutoCompactThreshold
	}
	var a *agent.Agent
	if deps.AgentFactory != nil {
		a = deps.AgentFactory(approver)
	}
	if a == nil {
		a = agent.New(agent.Config{
			AutoCompactThreshold: threshold,
			LoopDetection:        agentLoopDetection(deps.Config),
			Registry:             deps.Registry,
			Tools:                deps.Tools,
			Session:              deps.Sessions,
			CostTracker:          deps.CostTracker,
			Approver:             approver,
			Policy:               policy,
			SystemPrompt:         deps.SystemPrompt,
			Hooks:                deps.Hooks,
			SugarCache:           sugarCacheAgentConfig(deps.Config),
			ConduitShadow:        conduitShadowAgentConfig(deps.Config),
		})
	}

	conv := conversation.New()
	if deps.Version != "" {
		conv.SetVersion(deps.Version)
	} else {
		conv.SetVersion("v1")
	}

	ctxMgr := agent.NewContextManager(threshold)

	var statusRunner *statusline.Runner
	if deps.Config != nil && !deps.RemoteWorkspace {
		statusRunner = statusline.NewWithFilter(deps.Config.StatusLine, deps.WorkingDir, deps.Config.OutputFilter())
	}

	slashCommands := LoadSlashRegistry(deps.WorkingDir, deps.Skills)
	slashEntries := buildAutocompleteEntries(slashCommands.HelpRows())
	inputModel := input.New()
	if deps.Config != nil {
		inputModel.SetMaxRows(deps.Config.Behavior.MaxInputRows)
	}
	workflowLoader := workflow.NewLoader(deps.WorkingDir)
	if deps.RemoteWorkspace {
		// Remote project discovery is opt-in and runs outside Update.
		workflowLoader = workflow.NewRemoteLoader()
	}
	app := &App{
		deps:                 deps,
		topbar:               topbar.New(),
		conversation:         conv,
		showWelcome:          true,
		input:                inputModel,
		approval:             approval.New(),
		jobsPanel:            jobs_ui.New(),
		agentView:            agentview.New(),
		workflowView:         workflowview.New(),
		picker:               picker.New("", ""),
		prompt:               prompt.New(""),
		spinner:              spinner.New(),
		autocomplete:         autocomplete.New(slashEntries),
		slashCommands:        slashCommands,
		slashEntries:         slashEntries,
		agent:                a,
		approver:             approver,
		permissionPolicy:     policy,
		permissionBase:       basePolicy,
		jobs:                 deps.Jobs,
		workflow:             deps.Workflow,
		workflowLoader:       workflowLoader,
		backups:              deps.Backups,
		mcp:                  deps.MCP,
		contextMgr:           ctxMgr,
		statusLine:           statusRunner,
		startedAt:            time.Now(),
		jobSeqSeen:           map[string]int64{},
		jobTerminalSeen:      map[string]bool{},
		jobWorktreeSeen:      map[string]bool{},
		jobAnnounced:         map[string]bool{},
		workflowTerminalSeen: map[string]bool{},
	}

	if deps.Jobs != nil {
		if cfg := deps.Config; cfg != nil {
			for slug, pc := range cfg.Providers {
				if pc.DefaultModel != "" {
					deps.Jobs.SetProviderDefaultModel(slug, pc.DefaultModel)
				}
			}
			if cfg.Default.Provider != "" && cfg.Default.Model != "" {
				deps.Jobs.SetProviderDefaultModel(cfg.Default.Provider, cfg.Default.Model)
			}
		}
		// Fan every snapshot transition from the manager into Update.
		// The callback runs off the Bubble Tea thread; sendMsg is set
		// by the host after tea.NewProgram (see main.go).
		deps.Jobs.Subscribe(func(snap jobs.Snapshot) {
			if app.sendMsg != nil {
				app.sendMsg(jobUpdateMsg{Snap: snap})
			}
		})
	}

	if deps.Workflow != nil {
		// Fan every workflow run transition into Update via the same
		// off-thread sendMsg bridge used for background jobs.
		deps.Workflow.Subscribe(func(u workflow.RunUpdate) {
			if app.sendMsg != nil {
				app.sendMsg(workflowUpdateMsg{Run: u.Run})
			}
		})
	}

	app.refreshTopBar()
	if deps.ResumeHydrate {
		if cur := deps.Sessions.Current(); cur != nil {
			app.showResumedSession(cur)
		}
	}
	app.announceModelNotices()
	app.announceInstructions()
	return app, nil
}

func sugarCacheAgentConfig(cfg *config.Config) agent.SugarCacheConfig {
	if cfg == nil || !cfg.SugarIsEnabled() {
		return agent.SugarCacheConfig{}
	}
	return agent.SugarCacheConfig{
		Enabled:   cfg.Sugar.EffectiveCacheMode() != "off",
		Mode:      provider.SugarCacheMode(cfg.Sugar.EffectiveCacheMode()),
		Retention: provider.SugarCacheRetention(cfg.Sugar.EffectiveCacheRetention()),
		Privacy:   provider.SugarPrivacyMode(cfg.Sugar.EffectivePrivacy()),
	}
}

func conduitShadowAgentConfig(cfg *config.Config) agent.ConduitShadowConfig {
	if cfg == nil || !cfg.SugarIsEnabled() {
		return agent.ConduitShadowConfig{}
	}
	return agent.ConduitShadowConfig{
		Enabled:         cfg.ConduitIsEnabled(),
		Timeout:         time.Duration(cfg.Conduit.TimeoutMS) * time.Millisecond,
		CapsuleMaxBytes: cfg.Conduit.CapsuleMaxBytes,
	}
}

// SetSendFunc wires the tea.Program.Send bridge. Host (main.go) calls
// this between tea.NewProgram and prog.Run so off-thread callbacks (the
// jobs.Manager subscriber) can post messages into the Update loop.
func (a *App) SetSendFunc(fn func(tea.Msg)) {
	a.sendMsg = fn
	a.approver.SetNotify(func() {
		if a.sendMsg != nil {
			a.sendMsg(approvalPendingMsg{})
		}
	})
	// Wired here rather than at construction: the hook posts a message, and
	// there is nowhere to post one until the bridge exists.
	a.wireSkillGrants()
}

// Approver returns the App's uiApprover so the host can inject it as the
// jobs.Manager parent approver. Hidden behind the agent.Approver
// interface because that's what jobs.Manager wants.
func (a *App) Approver() agent.Approver {
	return a.approver
}

func (a *App) Init() tea.Cmd {
	return tea.Batch(
		a.automaticUpdateCheck(),
		tickTopbar(),
		a.refreshGitBranch(),
		func() tea.Msg { return approvalPendingMsg{} },
	)
}

func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	sized := a.width > 0 && a.height > 0
	model, cmd := a.updateInner(msg)
	// Convert any rendered messages the inner handlers queued on the
	// conversation into tea.Println commands so they commit to the
	// terminal's native scrollback above the live region. This is the
	// single choke-point that knows about Println; all call sites stay
	// as plain `a.conversation.Append*` etc.
	drained := a.conversation.DrainEmits()
	if len(drained) == 0 {
		return model, cmd
	}
	// Startup notices can still be followed by the welcome splash. After
	// that first frame, retire it as soon as new transcript output arrives.
	if sized {
		a.showWelcome = false
	}
	// One print message preserves FIFO ordering. tea.Batch-ing one Println per
	// block lets the runtime deliver them concurrently and visibly reorder a
	// rejection/system note pair under load.
	printCmd := tea.Println(strings.Join(drained, "\n"))
	if cmd != nil {
		return model, tea.Batch(printCmd, cmd)
	}
	return model, printCmd
}

func (a *App) updateInner(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case updateTick:
		return a, a.automaticUpdateCheck()
	case updateDone:
		return a.finishUpdate(msg)
	case tea.WindowSizeMsg:
		widthChanged := a.width > 0 && msg.Width != a.width
		a.resize(msg.Width, msg.Height)
		// Windows Terminal can reflow old logo rows above the live region.
		// Only clear a window we own, before any transcript has been printed.
		if widthChanged && a.deps.DedicatedTerminal && a.showWelcome && a.conversation.IsEmpty() && !a.modalOwnsKeyboard() {
			return a, tea.ClearScreen
		}
		return a, nil

	case tea.KeyMsg:
		if a.updates.installing {
			if a.updates.cancel != nil && (msg.Type == tea.KeyCtrlC || msg.Type == tea.KeyEsc) {
				a.updates.cancel()
			} else if msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace || msg.Type == tea.KeyBackspace {
				var cmd tea.Cmd
				a.input, cmd = a.input.Update(msg)
				return a, cmd
			}
			return a, nil
		}
		if a.worktreeBusy {
			if a.worktreeCancel != nil && (msg.Type == tea.KeyCtrlC || msg.Type == tea.KeyEsc) {
				a.worktreeCancel()
				return a, nil
			}
			// Preserve a draft until the operation completes. Do not
			// dispatch a new command against an in-flight Git mutation.
			if msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace || msg.Type == tea.KeyBackspace {
				var cmd tea.Cmd
				a.input, cmd = a.input.Update(msg)
				return a, cmd
			}
			return a, nil
		}
		return a.handleKey(msg)

	case input.SubmitMsg:
		if a.updates.installing {
			a.input.SetValue(msg.Text)
			return a, nil
		}
		if a.worktreeBusy {
			return a, nil
		}
		cmd, args, command := a.slashRegistry().Parse(msg.Text)
		// Replies and one-use shell confirmations belong to a single request.
		// Keep both out of prompt recall, including unsuccessful attempts.
		if literalCommandInput(cmd, args) {
			a.historyIdx, a.historyDraft = len(a.promptHistory), ""
		} else {
			a.recordHistory(msg.Text)
		}
		// Force-close the autocomplete popup at the start of the submit
		// path so it doesn't linger across a send (the buffer is about
		// to be reset anyway, but be explicit — cheaper than audit).
		a.autocomplete.Close()
		// Slash commands are UI-side concerns: they don't hit the LLM.
		// Intercept them before startTurn so /spawn, /jobs, /cancel etc.
		// take effect immediately without invoking agent.Run.
		if command {
			return a.handleSlashCommand(cmd, args, msg.Text)
		}
		if slashCommandText(msg.Text) {
			a.input.Reset()
			a.conversation.AppendSystem(unknownSlashCommandMessage(msg.Text))
			return a, nil
		}
		if prompt, ok := escapedSlashPrompt(msg.Text); ok {
			if a.streaming {
				a.queueInput(prompt)
				return a, nil
			}
			return a.startTurn(prompt, true)
		}
		if a.streaming {
			a.queueInput(msg.Text)
			return a, nil
		}
		return a.startTurn(msg.Text, true)

	case jobUpdateMsg:
		if msg.Snap.State.IsTerminal() {
			a.checkBudgetWarning()
		}
		if a.agentView.Visible() && a.jobs != nil {
			a.agentView.SetJobs(a.jobs.List())
		}
		a.refreshJobTranscript(msg.Snap)
		if a.workflowView.Visible() && a.workflow != nil {
			// A workflow's agents are ordinary jobs; refresh the live
			// view so agent rows track job-state transitions too.
			a.workflowView.SetRuns(a.workflow.List())
		}
		return a.handleJobUpdate(msg.Snap)

	case workflowDiscoveryMsg:
		return a.finishWorkflowDiscovery(msg)
	case workflowUpdateMsg:
		if a.workflowView.Visible() && a.workflow != nil {
			a.workflowView.SetRuns(a.workflow.List())
		}
		return a.handleWorkflowUpdate(msg.Run)

	case rateLimitMsg:
		return a.rateLimit(msg)
	case agentEventMsg:
		return a.handleAgentEvent(msg.ev)

	case agentEventBatch:
		return a.reentrantHandle(msg)

	case agentDoneMsg:
		a.retryAt = time.Time{}
		a.steering = nil
		if a.pendingSteers > 0 {
			a.conversation.AppendSystem(fmt.Sprintf("%d steering messages were not applied before the turn ended. Recall with Up.", a.pendingSteers))
			a.pendingSteers = 0
		}
		a.streaming = false
		a.spinner.Stop()
		a.flushGoalText()
		a.conversation.FinaliseAgent()
		a.finishTurnProgress()
		if a.activeSource != nil {
			if !a.turnFailed {
				a.conversation.AppendSystem(a.activeSource.CheckCitations(a.lastAgentText))
			}
			a.activeSource = nil
		}
		a.finishPlanTurn()
		if !a.turnFailed && !a.conversation.Verbose() {
			if summary := a.activity.summary(); summary != "" {
				a.conversation.AppendSystem(summary)
			}
		}
		a.activity = turnActivity{}
		a.clearOperation()
		// Release the turn ctx now that the goroutine has drained. In
		// the normal-exit path this is a no-op (ctx already done); in
		// the error-exit path EventError already cleared it. This is
		// the canonical clear.
		if a.cancelTurn != nil {
			a.cancelTurn()
			a.cancelTurn = nil
		}
		// However the turn ended -- completed, cancelled, errored -- a widening
		// it was given does not outlive it.
		if note := a.releaseSkillGrant(); note != "" {
			a.conversation.AppendSystem("skills: " + note)
		}
		// A self-paced loop that owns this turn decides whether to run again
		// -- unless the turn did not finish on its own terms.
		if a.goal.running() {
			if cmd := a.goalDone(); cmd != nil {
				return a, cmd
			}
		}
		if a.activeLoopID != "" {
			if a.turnFailed {
				a.stopLoopAfterFailedTurn()
			} else if cmd := a.onLoopTurnDone(); cmd != nil {
				return a, cmd
			}
		}
		if a.turnFailed {
			a.pauseQueuedInputs()
		}
		return a.startNextQueuedInput()

	case skillLoadedMsg:
		if msg.applied != nil {
			defer close(msg.applied)
		}
		if !a.streaming || msg.turnID != a.skillTurnID || (msg.ctx != nil && msg.ctx.Err() != nil) {
			return a, nil
		}
		// The model selected a skill mid-turn. Same containment as the typed
		// path: trusted scopes only, deny floors intact, released when the turn
		// ends. Applied here rather than in the tool because this is the
		// goroutine that may touch App state.
		if note := a.applySkillGrant(msg.skill); note != "" {
			a.conversation.AppendSystem("skills: " + note)
		}
		return a, nil

	case loopTickMsg:
		ls, ok := a.loops[msg.id]
		if !ok || ls.stopped || ls.mode != loopInterval {
			return a, nil // loop stopped or gone → stop ticking
		}
		if a.streaming || a.queuePaused || (slashCommandText(ls.body) && a.input.Value() != "") {
			// The previous body is still running. Queueing another copy on
			// every tick grew the queue without bound when the body outlasts
			// the interval. Also avoid overwriting a reclaimed draft with
			// an automatic slash command.
			return a, loopTick(ls.id, ls.interval)
		}
		return a, tea.Batch(a.runLoopBody(ls), loopTick(ls.id, ls.interval))

	case localReadDone:
		return a.finishLocalRead(msg)

	case catalogRefreshDone:
		return a.finishCatalogRefresh(msg)

	case planCheckDone:
		return a.finishPlanCheck(msg)

	case preflightDoneMsg:
		return a.handlePreflightDone(msg)

	case compactDoneMsg:
		model, cmd := a.handleCompactDone(msg)
		a.checkBudgetWarning()
		if a.goal.running() && !a.streaming {
			a.finishGoal("compaction stopped")
		}
		return model, cmd

	case approval.ResultMsg:
		a.resolveApprovalResult(msg)
		return a, nil

	case mcpRestartedMsg:
		unregisterMCPClientTools(a.deps.Tools, msg.Previous)
		if msg.Err != nil {
			a.conversation.AppendSystem(formatMCPRestartError(msg.Name, msg.Report, msg.Err))
			return a, nil
		}
		registrations := mcp.RegisterTools(a.deps.Tools, []*mcp.Client{msg.Client})
		registered := 0
		for _, registration := range registrations {
			if registration.Status == "registered" {
				registered++
			}
		}
		if msg.Report.Remote {
			a.conversation.AppendSystem(fmt.Sprintf("mcp restart: %s running at %s (%d tools registered)", msg.Name, msg.Report.RemoteOrigin, registered))
			return a, nil
		}
		a.conversation.AppendSystem(fmt.Sprintf(
			"mcp restart: %s running (pid %d, %d tools registered)",
			msg.Name,
			msg.Report.PID,
			registered,
		))
		return a, nil

	case catalogSwitchDone:
		return a.handleCatalogSwitchDone(msg)

	case worktreeList:
		a.conversation.AppendSystem(a.deps.Config.OutputFilter().Text(terminaltext.Clean(string(msg))))
		return a, nil
	case worktreeDone:
		a.worktreeBusy = false
		a.worktreeCancel = nil
		if msg.preview.hash != "" {
			a.transfer = msg.preview
		}
		a.conversation.AppendSystem(a.deps.Config.OutputFilter().Text(terminaltext.Clean(msg.message)))
		return a, nil
	case shellStopped:
		if s := a.deps.Sessions.Current(); s != nil && s.ID == msg.session {
			a.conversation.AppendSystem(terminaltext.Clean(msg.text))
		}
		return a, nil
	case sideAnswer:
		a.finishSide(msg)
		a.checkBudgetWarning()
		return a, nil
	case forkReady:
		return a.finishFork(msg)
	case reviewReady:
		return a.startReview(msg)

	case patchReady:
		if a.patch != nil && a.patch == msg.request && a.jobsPanel.Visible() {
			a.jobsPanel.ShowPatch(a.patch.title, msg.body)
		}
		return a, nil

	case picker.SelectMsg:
		if msg.Instance != a.picker.Instance() || msg.PickerID != a.picker.ID() {
			return a, nil
		}
		switch msg.PickerID {
		case "model-options":
			return a, a.closeModelOptions(msg.Item)
		case "rewind", "confirm-rewind":
			return a.selectRewind(msg)
		case "diff":
			return a, a.openPatch(msg.Item)
		case "provider":
			// Selecting a provider that has no key yet opens the key
			// prompt instead of attempting a switch that would fail at
			// the first turn. Everything else goes through the normal
			// switch path.
			if !a.providerHasKey(msg.Item.ID) {
				return a, a.openProviderKeyPrompt(msg.Item.ID)
			}
			return a.chooseProvider(msg.Item.ID)
		case "model":
			current, _ := a.deps.Registry.Active()
			if current == nil || current.Slug() != a.modelPickerProvider {
				return a, nil
			}
			return a.selectModel(msg.Item.ID, a.modelPickerSession)
		case "session":
			// Selecting the session already loaded would tear down and rebuild
			// the one the user is sitting in, losing nothing but achieving
			// nothing either. Say so instead.
			if cur := a.deps.Sessions.Current(); cur != nil && cur.ID == msg.Item.ID {
				a.conversation.AppendSystem("resume: already in this session")
				return a, nil
			}
			return a.resumeSessionByID(msg.Item.ID, "resume")
		}
		return a, nil

	case picker.CloseMsg:
		if msg.PickerID == "model-options" && msg.Instance == a.picker.Instance() {
			return a, a.closeModelOptions(picker.Item{})
		}
		return a, nil

	case prompt.SubmitMsg:
		return a.handlePromptSubmit(msg)

	case prompt.CancelMsg:
		if msg.Revision == a.prompt.Revision() {
			a.cancelKeyValidation()
		}
		return a, nil

	case agentview.CloseMsg:
		a.agentDispatchFocused = false
		a.input.Focus()
		return a, nil

	case agentview.OpenMsg:
		return a.openJobTranscript(msg.JobID, "agent")

	case agentview.FollowMsg:
		return a.handleAgentFollow(msg.JobID)

	case agentview.PeekMsg:
		return a.handleAgentPeek(msg.JobID)

	case agentview.CancelMsg:
		return a.handleAgentCancel(msg.JobID)

	case agentview.AnswerMsg:
		return a.handleAgentAnswer(msg.JobID)

	case agentview.InjectMsg:
		return a.handleAgentInject(msg.JobID)

	case agentview.IgnoreMsg:
		return a.handleAgentIgnore(msg.JobID)

	case workflowview.CloseMsg:
		return a, nil

	case workflowview.OpenMsg:
		return a.openJobTranscript(msg.JobID, "agent")

	case workflowview.CancelMsg:
		return a.handleWorkflowCancel(msg.RunID)

	case providerKeyValidatedMsg:
		return a.handleProviderKeyValidated(msg)

	case approvalPendingMsg:
		a.showPendingApproval()
		if a.sendMsg == nil && a.streaming {
			return a, pollApproverFallback()
		}
		return a, nil

	case toolOutputFlushMsg:
		return a, a.flushToolOutput()

	case tickTopbarMsg:
		// Cheap liveness sweep. The approver notifies when an envelope is
		// abandoned, but an embedder without a Send bridge never receives that
		// notify — the tick is the backstop that still closes a dead modal.
		a.showPendingApproval()
		a.refreshTopBar()
		branchCmd := a.refreshGitBranch()
		var statusCmd tea.Cmd
		if !a.gitBranchInFlight {
			statusCmd = a.renderStatusLine(false)
		}
		return a, tea.Batch(tickTopbar(), branchCmd, statusCmd)

	case gitBranchMsg:
		a.gitBranchInFlight = false
		a.gitBranch = msg.branch
		a.refreshTopBar()
		// The first external statusline render may have raced the initial branch
		// lookup. Let it run once more with the populated snapshot.
		if a.statusLine != nil && a.statusLine.Enabled() {
			a.statusLineLastRun = time.Time{}
			return a, a.renderStatusLine(false)
		}
		return a, nil

	case statusLineMsg:
		if msg.seq == a.statusLineInFlight {
			a.statusLineInFlight = 0
		}
		if msg.seq == a.statusSeq {
			if msg.err == nil {
				a.lastStatusLineErr = nil
				a.topbar.SetCustomLine(msg.line)
				if msg.manual {
					a.conversation.AppendSystem("statusline: refreshed")
				}
			} else {
				a.lastStatusLineErr = msg.err
				a.topbar.SetCustomLine("")
				if msg.manual {
					a.conversation.AppendSystem("statusline: error: " + msg.err.Error())
				}
			}
		}
		return a, nil

	case ollamaPullMsg:
		return a.handlePullFrame(msg)
	case ollamaRemovalMsg:
		return a.handleRemovalResult(msg)
	case ollamaInfoMsg:
		if msg.err != nil {
			a.ollamaError(msg.err)
		} else {
			a.conversation.AppendSystem(a.deps.Config.OutputFilter().Text(terminaltext.Clean(msg.text)))
		}
		return a, nil
	}

	// handleKey already routed keyboard input to the foremost modal.
	// A picker behind an approval still needs its loader replies and
	// refresh timers, or it can remain stuck loading after dismissal.
	var cmds []tea.Cmd
	if a.picker.Visible() {
		var cmd tea.Cmd
		a.picker, cmd = a.picker.Update(msg)
		cmds = append(cmds, cmd)
	} else if a.approval.Visible() {
		var cmd tea.Cmd
		a.approval, cmd = a.approval.Update(msg)
		cmds = append(cmds, cmd)
	} else if a.jobsPanel.Visible() {
		var cmd tea.Cmd
		a.jobsPanel, cmd = a.jobsPanel.Update(msg)
		cmds = append(cmds, cmd)
	} else if a.agentView.Visible() {
		var cmd tea.Cmd
		a.agentView, cmd = a.agentView.Update(msg)
		cmds = append(cmds, cmd)
	} else if a.workflowView.Visible() {
		var cmd tea.Cmd
		a.workflowView, cmd = a.workflowView.Update(msg)
		cmds = append(cmds, cmd)
	} else {
		var cmd tea.Cmd
		before := a.input.Value()
		a.input, cmd = a.input.Update(msg)
		cmds = append(cmds, cmd)
		a.conversation, cmd = a.conversation.Update(msg)
		cmds = append(cmds, cmd)
		// An asynchronous paste can change the draft. Cursor blinks and
		// spinner ticks must not reset a selection or reopen a dismissed menu.
		if a.input.Value() != before {
			a.refreshAutocomplete()
		}
	}
	if a.spinner.Active() {
		var cmd tea.Cmd
		a.spinner, cmd = a.spinner.Update(msg)
		cmds = append(cmds, cmd)
	}
	return a, tea.Batch(cmds...)
}

func (a *App) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Bubble Tea can group ordinary characters into a single KeyRunes.
	// Bracket these like paste so a literal word cannot trigger a modal
	// shortcut (including "enter" in the agent task composer).
	// The transcript reader distinguishes typed /query from actual paste.
	typedSearch := a.jobsPanel.Visible() && len(msg.Runes) > 0 && msg.Runes[0] == '/'
	if msg.Type == tea.KeyRunes && !msg.Alt && len(msg.Runes) > 1 && !typedSearch {
		msg.Paste = true
	}
	if !a.approval.Visible() {
		a.lastKey = time.Now()
	}

	// Only a visible selection owns navigation and acceptance keys. A
	// modal, an empty result set or a literal "enter" must not pick a row.
	if !msg.Alt && a.autocomplete.Visible() && a.autocomplete.Count() > 0 && !a.modalOwnsKeyboard() {
		switch msg.Type {
		case tea.KeyEsc:
			a.autocomplete.Close()
			return a, nil
		case tea.KeyTab, tea.KeyEnter:
			verb := a.autocomplete.SelectedVerb()
			if a.autocomplete.Kind() == autocomplete.KindFile {
				return a, a.acceptMentionAutocomplete(verb)
			}
			// Only a fully typed /update plus Enter requests installation.
			// Tab and partial matches still complete the verb for check/notes.
			if msg.Type == tea.KeyEnter && verb == "update" && a.input.Value() == "/update" {
				a.autocomplete.Close()
				break
			}
			if bareSlashVerb(a.input.Value()) {
				return a, a.acceptAutocomplete(verb)
			}
		case tea.KeyUp, tea.KeyDown, tea.KeyCtrlN, tea.KeyCtrlP, tea.KeyCtrlK, tea.KeyCtrlJ:
			if msg.Type == tea.KeyCtrlJ && a.input.Value() == "/spawn" {
				a.autocomplete.Close()
				break
			}
			var cmd tea.Cmd
			a.autocomplete, cmd = a.autocomplete.Update(msg)
			return a, cmd
		}
	}

	// Reviewing a held approval outranks steering: the turn or job behind it
	// is blocked. An open completion popup has already taken Tab above.
	if msg.Type == tea.KeyTab && !msg.Alt && a.approvalHeldByDraft() {
		a.showNextApproval()
		if a.approval.Visible() {
			return a, nil
		}
	}

	// Permission mode remains live for the duration of a turn. Keep this ahead
	// of the approval prompt so manual → accept-edits/auto can release an
	// approval that is already waiting. Other modal workspaces retain ownership
	// of their keyboard shortcuts.
	shortcut := msg.String()
	if shortcut == "shift+tab" && !a.prompt.Visible() && !a.picker.Visible() && !a.jobsPanel.Visible() && !a.agentView.Visible() && !a.workflowView.Visible() {
		a.cyclePermissionMode()
		return a, nil
	}

	if a.review != nil && !a.streaming && !a.modalOwnsKeyboard() && (shortcut == "ctrl+c" || shortcut == "esc") {
		a.review.cancel()
		a.review = nil
		a.conversation.AppendSystem("review cancelled before launch")
		return a, nil
	}
	if a.catalogSwitch != nil && (shortcut == "ctrl+c" || shortcut == "esc" && !a.modalOwnsKeyboard()) {
		a.finishCatalogSwitch()
		a.conversation.AppendSystem("model lookup cancelled")
		a.parkCancelledQueue()
		return a, nil
	}

	switch shortcut {
	case "ctrl+p":
		if a.picker.Visible() && !a.approval.Visible() && !a.prompt.Visible() {
			// The picker uses Ctrl+P and Ctrl+N to navigate its rows.
			break
		}
		if a.modalOwnsKeyboard() {
			return a, nil
		}
		return a, a.openProviderPicker()
	case "alt+m":
		// Bubble Tea v1 cannot distinguish Ctrl+M from Enter. Alt+M has a
		// distinct event when the terminal reports Alt, so it cannot be
		// mistaken for a draft-submitting Enter.
		if a.modalOwnsKeyboard() {
			return a, nil
		}
		return a, a.openModelPicker()
	case "ctrl+c":
		if a.streaming {
			// First Ctrl+C while streaming cancels the turn's context (provider
			// request, pending approval, running tool) and clears cancelTurn so a
			// second press during the drain is a no-op rather than a quit.
			// a.streaming stays set: agentDoneMsg clears it when the channel closes.
			// turnFailed is recorded now because the provider may already have
			// buffered success, and a self-paced loop must not restart after drain.
			a.requestTurnStop()
			// Ctrl+C cancels the user's own turn. A background job's approval
			// is not part of that turn: rejecting it here would stop work the
			// user never asked to stop, just because its prompt happened to be
			// the one on screen.
			if a.approval.Visible() && a.approvalOrigin == originForeground {
				a.rejectVisibleApproval("cancelled")
			}
			a.parkCancelledQueue()
			a.showPendingApproval()
			return a, nil
		}
		if a.prompt.Visible() {
			a.cancelKeyValidation()
			a.prompt.Hide()
			return a, nil
		}
		if a.approval.Visible() {
			// Nothing else is in flight, so Ctrl+C can only mean the prompt on
			// screen. Unlike the streaming branch this is a deliberate answer
			// to what is displayed, so it applies whatever the origin.
			a.rejectVisibleApproval("cancelled")
			a.showPendingApproval()
			return a, nil
		}
		if a.picker.Visible() {
			a.picker.Hide()
			a.modelOptions = nil
			return a, nil
		}
		// Close only the foremost idle workspace. A second Ctrl+C can
		// clear a draft or quit once the prompt owns the keyboard again.
		if a.patch != nil {
			a.closePatch()
			return a, nil
		}
		if a.jobsPanel.Visible() {
			a.jobsPanel.Hide()
			return a, nil
		}
		if a.agentView.Visible() {
			if a.agentDispatchFocused {
				a.agentDispatchFocused = false
				a.input.Reset()
				a.input.Blur()
			} else {
				a.agentView.Hide()
				a.input.Focus()
			}
			return a, nil
		}
		if a.workflowView.Visible() {
			a.workflowView.Hide()
			return a, nil
		}
		if a.input.Value() != "" {
			a.input.Reset()
			a.autocomplete.Close()
			return a, nil
		}
		if a.ollamaPull != nil {
			a.cancelOllamaPull()
			return a, nil
		}
		return a, tea.Quit
	case "ctrl+d":
		if !a.streaming && !a.prompt.Visible() && !a.approval.Visible() && !a.picker.Visible() && !a.jobsPanel.Visible() && !a.agentView.Visible() && !a.workflowView.Visible() && a.input.Value() == "" {
			a.cancelOllamaPull()
			return a, tea.Quit
		}
	case "ctrl+l":
		if a.modalOwnsKeyboard() {
			return a, nil
		}
		return a.handleClearCommand(nil)
	}

	if a.prompt.Visible() {
		var cmd tea.Cmd
		a.prompt, cmd = a.prompt.Update(msg)
		if a.keyValidation != nil && a.prompt.Revision() != a.keyValidation.revision {
			a.cancelKeyValidation()
		}
		return a, cmd
	}
	if a.approval.Visible() {
		var cmd tea.Cmd
		a.approval, cmd = a.approval.Update(msg)
		return a, cmd
	}
	if a.picker.Visible() {
		if msg.Type == tea.KeyCtrlO && !msg.Alt && a.picker.ID() == "model" {
			a.openModelOptions()
			return a, nil
		}
		if msg.Type == tea.KeyCtrlT && !msg.Alt && a.picker.ID() == "model" {
			a.setModelPickerScope(!a.modelPickerSession)
			return a, nil
		}
		// Intercept ctrl+a on the provider picker to jump into the
		// API-key-entry flow for the focused row. Everything else falls
		// through to the picker's own Update.
		if shortcut == "ctrl+a" && a.picker.ID() == "provider" {
			if slug := a.picker.CursorID(); slug != "" {
				return a, a.openProviderKeyPrompt(slug)
			}
		}
		var cmd tea.Cmd
		a.picker, cmd = a.picker.Update(msg)
		return a, cmd
	}
	if a.jobsPanel.Visible() {
		var cmd tea.Cmd
		a.jobsPanel, cmd = a.jobsPanel.Update(msg)
		if a.patch != nil && !a.jobsPanel.Visible() {
			a.closePatch()
		}
		return a, cmd
	}
	if a.agentView.Visible() {
		// Agent View has two explicit focus states. List focus owns navigation
		// and row actions; n enters the task composer. This prevents printable
		// shortcuts (p/c/i/x/o) from becoming accidental draft text.
		if !a.agentDispatchFocused {
			if msg.String() == "n" {
				a.agentDispatchFocused = true
				a.input.Reset()
				a.input.Focus()
				return a, nil
			}
			var cmd tea.Cmd
			a.agentView, cmd = a.agentView.Update(msg)
			if !a.agentView.Visible() {
				a.agentDispatchFocused = false
				a.input.Focus()
			}
			return a, cmd
		}

		if msg.String() == "enter" && !strings.HasSuffix(a.input.ValueBeforeCursor(), "\\") {
			text := strings.TrimSpace(a.input.Value())
			if text == "" {
				a.agentDispatchFocused = false
				a.input.Blur()
				return a, nil
			}
			a.input.Reset()
			model, cmd := a.handleSpawnCommand([]string{text})
			if a.jobs != nil {
				a.agentView.Show(a.jobs.List())
			}
			a.agentDispatchFocused = false
			a.input.Blur()
			return model, cmd
		}
		if msg.String() == "esc" {
			a.input.Reset()
			a.agentDispatchFocused = false
			a.input.Blur()
			return a, nil
		}
		var cmd tea.Cmd
		a.input, cmd = a.input.Update(msg)
		return a, cmd
	}
	if a.workflowView.Visible() {
		var cmd tea.Cmd
		a.workflowView, cmd = a.workflowView.Update(msg)
		return a, cmd
	}
	if msg.Type == tea.KeyTab && !msg.Alt && a.steering != nil && a.cancelTurn != nil {
		if draft := a.input.Value(); strings.TrimSpace(draft) != "" && !strings.HasPrefix(strings.TrimSpace(draft), "/") {
			if a.steerTurn(draft) {
				a.recordHistory(draft)
				a.input.Reset()
				a.autocomplete.Close()
			}
			return a, nil
		}
	}
	// Preserve normal cursor movement whenever the input contains text.
	if msg.String() == "left" && a.canOpenAgentsFromInput() {
		a.showAgentView()
		return a, nil
	}
	// Up/Down page through previously submitted prompts, shell-style — but
	// only when the caret is at the top/bottom of the buffer, so multi-line
	// editing keeps normal caret movement. The autocomplete popup, when
	// visible, consumes Up/Down earlier and never reaches here.
	switch msg.String() {
	case "up":
		if a.input.AtFirstLine() && a.historyPrev() {
			return a, nil
		}
	case "down":
		if a.input.AtLastLine() && a.historyNext() {
			return a, nil
		}
	}
	var cmd tea.Cmd
	a.input, cmd = a.input.Update(msg)
	// After input has consumed the key, refresh the popup so it opens
	// on "/" and closes when a space lands or the slash disappears.
	a.refreshAutocomplete()
	return a, cmd
}

// refreshAutocomplete recomputes the popup state from the current input
// buffer. Called after every input-mutating key path so the popup
// tracks what the user is typing. Closes when any modal is up (they
// block the input anyway), when the buffer no longer starts with "/",
// or when whitespace landed after the verb.
func (a *App) refreshAutocomplete() {
	if a.modalOwnsKeyboard() {
		a.autocomplete.Close()
		return
	}
	text := a.input.Value()

	// A second slash escapes a literal prompt, even if it spells a command.
	if bareSlashVerb(text) {
		// Restore the slash entry set if we'd swapped in the file index.
		if a.autocomplete.Kind() == autocomplete.KindFile {
			a.autocomplete.SetEntries(a.slashEntries)
		}
		a.autocomplete.SetKind(autocomplete.KindSlash)
		filter := strings.TrimPrefix(text, "/")
		// Exact hidden aliases remain dispatchable without the popup
		// rewriting them to a longer command that shares their prefix.
		if cmd, ok := a.slashRegistry().Lookup(filter); ok && cmd.Hidden {
			a.autocomplete.Close()
			return
		}
		a.autocomplete.SetWidth(a.width)
		if a.autocomplete.Visible() {
			a.autocomplete.SetFilter(filter)
		} else {
			a.autocomplete.Open(filter)
		}
		return
	}

	// Answers and verification commands are literal input, even with @.
	if cmd, args, _ := parseSlashCommandFields(text); literalCommandInput(cmd, args) {
		a.autocomplete.Close()
		return
	}
	// File-mention completer: the token ending at the caret is "@query".
	start, end, query, ok := activeMentionTokenAtCursor(text, a.input.CursorByteOffset())
	if !ok {
		a.autocomplete.Close()
		return
	}
	if a.deps.RemoteWorkspace {
		// @file expansion currently reads local files. Remote workspaces use
		// read_file explicitly until mention indexing is backend-aware.
		a.autocomplete.Close()
		return
	}
	if !a.fileIndexBuilt {
		a.fileIndex = buildMentionEntries(a.deps.WorkingDir)
		a.fileIndexBuilt = true
	}
	a.mentionStart = start
	a.mentionEnd = end
	// Only swap the (potentially large) file list in when entering file
	// mode; on subsequent keystrokes the entries are already loaded and we
	// just re-filter.
	if a.autocomplete.Kind() != autocomplete.KindFile {
		a.autocomplete.SetEntries(a.fileIndex)
		a.autocomplete.SetKind(autocomplete.KindFile)
	}
	a.autocomplete.SetWidth(a.width)
	if a.autocomplete.Visible() {
		a.autocomplete.SetFilter(query)
	} else {
		a.autocomplete.Open(query)
	}
}

// acceptAutocomplete handles the user accepting a highlighted popup row
// (Tab, or Enter on a bare verb). For verbs whose only job is to open a
// selection modal — /provider and /model and their plural aliases — we
// skip the fill-the-buffer dance and open the picker straight away, so
// the user picks from a list instead of guessing a slug/id. Every other
// verb swaps the buffer for "/<verb> ": the trailing space feels natural
// to continue typing args after and trips refreshAutocomplete's close
// path on the next keystroke. Returns a tea.Cmd for the picker open
// (nil for the buffer-fill case).
func (a *App) acceptAutocomplete(verb string) tea.Cmd {
	a.autocomplete.Close()
	switch verb {
	case "provider", "providers":
		a.input.Reset()
		return a.openProviderPicker()
	case "diff":
		a.input.Reset()
		_, cmd := a.handleDiffCommand(nil)
		return cmd
	case "rewind":
		a.input.Reset()
		_, cmd := a.handleRewind(nil)
		return cmd
	case "model", "models":
		a.input.Reset()
		return a.openModelPicker()
	}
	a.input.SetValue("/" + verb + " ")
	return nil
}

// acceptMentionAutocomplete handles the user accepting a highlighted file row
// (Tab, or Enter). It splices "@<path> " over the active "@query" token in the
// buffer, closes the popup, and re-refreshes so the popup reflects the new
// buffer (the trailing space means the mention token is complete, so the
// popup stays closed until the next "@").
func (a *App) acceptMentionAutocomplete(path string) tea.Cmd {
	a.input.ReplaceMention(a.mentionStart, a.mentionEnd, path)
	a.autocomplete.Close()
	a.refreshAutocomplete()
	return nil
}

func (a *App) View() string {
	if a.width <= 0 || a.height <= 0 {
		return ""
	}
	// The secret-entry prompt already owns the full terminal rectangle.
	// Rendering the composer/status beneath it makes the inline frame taller
	// than the terminal and clips the modal on short windows.
	if a.prompt.Visible() {
		return a.prompt.View()
	}

	// Inline rendering: finalised messages live in the terminal's native
	// scrollback (committed via tea.Println on DrainEmits). The View()
	// return is only the live region that redraws at the bottom of the
	// terminal: the welcome splash or pending streaming content, any overlay
	// modal, the autocomplete popup, input, and topbar.
	status := a.topbar.View()
	in := a.input.View()
	if a.approval.Visible() || a.picker.Visible() {
		in = a.input.ViewBlurred()
	}
	if a.jobsPanel.Visible() {
		// The transcript owns n for search. Hide the task composer and
		// its conflicting shortcut until the reader returns to Agent View.
		in, status = "", ""
	} else if a.agentView.Visible() {
		// Agent View owns the screen's lifecycle summary and shortcut footer.
		// Keep the input geometry but use its task-oriented placeholder.
		placeholder := "press n to describe a task for a new agent"
		if a.agentDispatchFocused {
			placeholder = "describe a task for a new agent"
		}
		in = a.input.ViewWithPlaceholder(placeholder)
		status = ""
	} else if a.workflowView.Visible() {
		// Workflows are a full-screen navigator with their own footer.
		in = ""
		status = ""
	}
	pending := a.conversation.PendingView()
	approvalHint := a.approvalWaitingHint()

	overlay := ""
	if a.approval.Visible() {
		overlay = a.approval.View()
	} else if a.picker.Visible() {
		overlay = a.picker.View()
	} else if a.jobsPanel.Visible() {
		overlay = a.jobsPanel.View()
	} else if a.agentView.Visible() {
		// Agent View budgets for a one-line composer with two borders.
		// Fit extra draft lines without changing the navigation viewport.
		agents := a.agentView
		if a.mcp != nil {
			agents.SetMCPHealth(a.mcp.HealthSummary())
		}
		extra := lipgloss.Height(in) - 3
		if approvalHint != "" {
			extra++
		}
		if extra > 0 {
			agents.Resize(a.width, max(1, a.height-extra))
		}
		overlay = agents.View()
	} else if a.workflowView.Visible() {
		overlay = a.workflowView.View()
	} else if hint := a.stopHint(); hint != "" {
		overlay = hint
	} else if hint := a.retryHint(time.Now()); hint != "" {
		overlay = hint
	} else if a.spinner.Active() {
		overlay = a.spinner.View()
	} else if a.ollamaPull != nil {
		overlay = a.ollamaPull.hint(a.width)
	} else if a.updates.installing {
		overlay = "  Updating PacketCode…  Esc to cancel"
	}

	aboveInput := ""
	if !a.modalOwnsKeyboard() && a.autocomplete.Visible() {
		aboveInput = a.autocomplete.View()
	} else if approvalHint != "" {
		aboveInput = approvalHint
	} else if a.updates.available != "" && !a.modalOwnsKeyboard() && !a.streaming && overlay == "" {
		aboveInput = a.updateHint()
	}

	// Shift+Tab remains live during work and provider retry countdowns.
	if !a.modalOwnsKeyboard() {
		if hint := a.permModeHint(); hint != "" {
			if status != "" {
				status += "\n"
			}
			status += "  " + hint
		}
	}

	frame := layout.Frame(pending, overlay, aboveInput, in, status)
	if a.approval.Visible() || a.picker.Visible() {
		return fitModalFrame(frame, overlay, a.width, a.height)
	}
	if a.showWelcome && overlay == "" && pending == "" {
		if splash := a.conversation.WelcomeView(a.height - lipgloss.Height(frame)); splash != "" {
			return splash + "\n" + frame
		}
	}
	return frame
}

func fitModalFrame(frame, overlay string, width, height int) string {
	// Bubble Tea clips the top of an oversized inline frame. Hide the
	// underlying draft and pending output if they would obscure the
	// approval request or the picker's scope, search and first choices.
	if lipgloss.Height(frame) > height || lipgloss.Width(frame) > width {
		return overlay
	}
	return frame
}

// ────────────────────────────────────────────────────────────────────────────
// Internal helpers
// ────────────────────────────────────────────────────────────────────────────

// resize stores the new terminal dimensions and propagates width to
// components that wrap text. Inline rendering means the live region is
// just its natural height at the bottom of the terminal — the
// conversation no longer owns a fullscreen viewport, so we don't need
// to compute a body budget.
func (a *App) resize(w, h int) {
	a.width = w
	a.height = h
	a.topbar.SetWidth(w)
	a.input.Resize(w, 0)
	a.approval.Resize(w, h)
	modalH := h - 8
	if modalH < 8 {
		modalH = 8
	}
	a.jobsPanel.Resize(w, modalH)
	a.agentView.Resize(w, h)
	a.workflowView.Resize(w, modalH)
	a.picker.Resize(w, h)
	a.prompt.Resize(w, h)
	a.autocomplete.SetWidth(w)
	a.conversation.Resize(w, h)
	a.refreshDefaultStatusLine()
}

// modalOwnsKeyboard is the single guard for global shortcuts that open or
// mutate content beneath overlays. Escape/cancel and live permission cycling
// have their own explicit routing because those operations intentionally act
// on the visible modal or pending approval.
func (a *App) modalOwnsKeyboard() bool {
	return a.prompt.Visible() || a.approval.Visible() || a.picker.Visible() ||
		a.jobsPanel.Visible() || a.agentView.Visible() || a.workflowView.Visible()
}

// trunc returns s truncated to n runes (not bytes), adding nothing — just
// clips. Used for table-cell formatting.
func trunc(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// agentLoopDetection translates the behaviour config into the agent's loop
// settings. A nil config keeps the defaults, which is the same thing an
// unconfigured install gets.
func agentLoopDetection(cfg *config.Config) agent.LoopDetectionConfig {
	if cfg == nil {
		return agent.LoopDetectionConfig{}
	}
	return agent.LoopDetectionSettings(
		cfg.Behavior.LoopDetectionDisabled,
		cfg.Behavior.LoopDetectionWindow,
		cfg.Behavior.LoopDetectionThreshold,
	)
}

// CancelPendingRequests stops foreground work and releases any interactive
// waiters after the event loop exits, including a running local plan check.
func (a *App) CancelPendingRequests() {
	a.updates.stop()
	if a.catalogRefreshCancel != nil {
		a.catalogRefreshCancel()
	}
	if a.cancelTurn != nil {
		a.cancelTurn()
	}
	if a.approver != nil {
		a.approver.closeQuestions()
	}
	if a.worktreeCancel != nil {
		a.worktreeCancel()
	}
	if a.side != nil {
		a.side.cancel()
	}
	if a.fork != nil {
		a.fork.cancel()
	}
}
