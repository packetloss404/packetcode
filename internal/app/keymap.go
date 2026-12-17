package app

// Keymap descriptions exposed via /help. The actual key handling lives in
// App.handleKey — these strings are purely documentation.
var (
	GlobalKeys = []KeyHelp{
		{"Ctrl+P", "Open provider picker"},
		{"/model", "Open model picker (Alt+M when Alt is reported distinctly)"},
		{"Shift+Tab", "Cycle permission mode, including during an active turn (normal → accept edits → auto → plan)"},
		{"Ctrl+C", "Cancel generation, clear a draft, or quit from an empty prompt"},
		{"Ctrl+D", "Quit from an empty prompt"},
		{"Ctrl+L", "Clear screen (keep session)"},
		{"Esc", "Close jobs modal / approval / picker / autocomplete popup"},
	}
	ConversationKeys = []KeyHelp{
		{"terminal scrollback", "Review finalized turns with your terminal or tmux"},
		{"live region", "Shows the current streaming reply or tool call"},
	}
	ApprovalKeys = []KeyHelp{
		{"PgUp/PgDn · Ctrl+U/D", "Page through request details"},
		{"Home / End", "Jump to the first or last page of an approval"},
		{"↑/↓ · Enter", "Select and confirm an approval choice"},
		{"1 / Y", "Approve once"},
		{"2 / A", "Allow the tool for this session, or the exact shell command in any working directory"},
		{"3 / N / Esc", "Reject"},
	}
	InputKeys = []KeyHelp{
		{"Enter", "Send message or queue a follow-up"},
		{"Tab", "Steer an active turn with a draft when completion is closed"},
		{"Alt+Enter / \\ then Enter", "Insert newline (Ctrl+J also works while completion is closed)"},
		{"↑/↓", "Recall previous / next prompt (when caret is at top/bottom)"},
	}
	// AutocompleteKeys documents the slash-command autocomplete popup's
	// bindings. The popup opens automatically when the input buffer
	// starts with "/" and closes when a space lands after the verb.
	AutocompleteKeys = []KeyHelp{
		{"/", "Open popup (when buffer is empty or starts with /)"},
		{"//", "Send a literal leading slash"},
		{"↑/↓", "Move cursor"},
		{"Ctrl+N/P", "Move cursor (down/up)"},
		{"Ctrl+J/K", "Move cursor (down/up)"},
		{"Tab", "Accept highlighted suggestion"},
		{"Enter", "Accept when buffer is a bare verb; otherwise submit"},
		{"Esc", "Dismiss popup (keep typed text)"},
	}
	// PickerKeys includes the shortcuts specific to each picker.
	PickerKeys = []KeyHelp{
		{"↑/↓ · Ctrl+K/J", "Move cursor (up/down)"},
		{"Ctrl+P/N", "Move cursor (up/down)"},
		{"Home / End", "Jump to the first or last match"},
		{"PgUp/PgDn", "Move a half page"},
		{"Tab / Shift+Tab", "Next or previous section in grouped pickers"},
		{"Enter", "Select"},
		{"Ctrl+A", "Set/update provider API key in the provider picker"},
		{"Ctrl+T", "Toggle session-only selection in the model picker"},
		{"Ctrl+R", "Refresh the list in a picker with a loader"},
		{"Esc", "Close"},
		{"Ctrl+U", "Clear filter"},
		{"r", "Retry (error state)"},
		{"type", "Filter items"},
	}
	// SlashCommands enumerates every slash command the user can type
	// into the input bar. Displayed by /help; parsing lives in
	// internal/app/slashcmd.go and dispatch in App.handleSlashCommand.
	SlashCommands = []KeyHelp{
		{"/spawn [--provider <slug>] [--model <id>] [--computer <name>] [--write] [--] <prompt>", "Spawn a background agent locally or on a Packet Computer"},
		{"/agents", "List background agents"},
		{"/agents <id>", "View a background agent transcript"},
		{"/jobs", "List background jobs"},
		{"/jobs <id>", "View a job's transcript"},
		{"/jobs resubmit [id]", "Re-run a job abandoned by a previous app exit (new run, not a resumption)"},
		{"/cancel <id|all>", "Cancel a job"},
		{"/computers", "List registered Packet Computers"},
		{"/computers status <name>", "Show a registered computer's stored record"},
		{"/computers ssh <name> <user@host> <root> --fingerprint <SHA256:...>", "Register a pinned SSH computer"},
		{"/computers remove <name> --yes", "Remove a computer record"},
		{"/provider [add [slug]|slug]", "Open picker, add key, or switch active"},
		{"/providers", "Alias for /provider — open the provider picker"},
		{"/model [--session] [id]", "Pick a model for this session or save a default"},
		{"/models", "Alias for /model — open the model picker"},
		{"/effort [level]", "Show or set model reasoning effort"},
		{"/reasoning [off|concise|detailed]", "Show provider summaries separately from tools and effort"},
		{"/verbose [on|off]", "Toggle detailed tool output and legacy provider traces"},
		{"/new", "Start a fresh chat in this project"},
		{"/resume", "Search saved chats for this project"},
		{"/resume --legacy", "Browse older local chats without a workspace"},
		{"/resume <id>", "Resume a session by full ID or 8-char prefix"},
		{"/sessions", "List sessions"},
		{"/sessions resume <id>", "Resume a session by full ID or 8-char prefix"},
		{"/sessions rename <name>", "Rename the current session"},
		{"/sessions delete <id> --yes", "Delete a saved session"},
		{"/steer <correction>", "Guide the active turn at its next model request"},
		{"/image [path]", "Stage a local screenshot or list staged images"},
		{"/image send <prompt>", "Send the staged images with this prompt only"},
		{"/image drop <n>", "Remove one staged image"},
		{"/image clear", "Discard all staged images"},
		{"/map [token-budget]", "Show local source files and symbols within a budget"},
		{"/queue", "Review, edit or reorder queued prompts"},
		{"/queue list [page]", "List queued foreground prompts"},
		{"/queue edit <n> [new text]", "Edit a queued prompt in place or in the input bar"},
		{"/queue move <from> <to>", "Reorder queued prompts"},
		{"/queue take <n>", "Move a queued prompt to the input bar"},
		{"/queue pause", "Hold queued prompts after the current turn"},
		{"/queue resume", "Continue sending paused prompts"},
		{"/queue clear", "Clear queued foreground prompts"},
		{"/queue drop <n>", "Drop one queued prompt"},
		{"/btw <question>|--cancel", "Ask a separate question without tools"},
		{shellUsage, "List or stop local background shell commands"},
		{worktreeUsage, "Preview and confirm changes from managed Git worktrees"},
		{"/fork [--worktree] [id]", "Branch a conversation, optionally in a separate checkout"},
		{goalUsage, "Pursue a bounded objective · /goal status or stop"},
		{diffUsage, "Browse local Git changes and patches"},
		{reviewUsage, "Run four read-only reviewers and summarize findings"},
		{"/undo", "Undo the most recent file change"},
		{"/rewind", "Restore earlier conversation and optional local edits"},
		{"/context", "Show local estimates, tool schemas and request counts"},
		{"/compact [--preview] [--keep N]", "Preview locally or summarize older messages"},
		{"/compact --restore", "Recover the last pre-compaction history and keep later turns"},
		{"/instructions [review [dir]|allow <code>|refresh|off]", "Review and enable local AGENTS.md guidance for this chat"},
		{"/stats [days]", "Daily token, cache and model usage"},
		{"/limits [budget <USD|off> [percent]]", "View provider limits and monthly budget"},
		{"/cost", "Show cost breakdown (reset --yes to clear)"},
		{"/cost receipts [n]", "Review recent API usage, price tiers and estimated costs"},
		{"/cost catalog", "Show the offline or refreshed pricing source"},
		{"/cost refresh", "Fetch public model metadata from models.dev for this process"},
		{"/answer [id <text>|id --choice N|id --skip]", "List pending questions or reply to one by ID"},
		{"/plan [on|off]", "Toggle read-only research before editing"},
		{"/plan review", "Show the draft, approval and verification results"},
		{"/plan revise <feedback>", "Request a new read-only draft"},
		{"/plan approve <revision>", "Approve the reviewed draft without changing permissions"},
		{"/plan implement", "Start the approved plan under current permissions"},
		{"/plan verify <command>", "Preview a local verification command"},
		{"/plan verify --run <code>", "Run the exact check you previewed"},
		{"/loop [interval] <prompt>", "Repeat a prompt at an interval or after each turn"},
		{"/loop <interval> </command>", "Repeat a slash command at an interval"},
		{"/loop list", "Show active loops"},
		{"/loop stop [id|all]", "Stop one loop or all loops"},
		{"/workflows [run [--computer <name>] <name>|validate <name>|list|stop [id|all]|<id>]", "Run, validate, and monitor local or remote multi-agent workflows"},
		{"/trust [on|off]", "Show or set bypass permissions outside the Shift+Tab cycle"},
		{"/permissions", "Show or change tool approval policy"},
		{"/permissions explain <tool>", "Explain the current tool policy"},
		{"/permissions explain execute_command <command>", "Check literal shell text without running it"},
		{"/help", "Show this help message"},
		{"/clear", "Clear the transcript pane"},
		{"/statusline [refresh]", "Show or refresh the configured statusline command"},
		{"/mcp", "List configured MCP servers"},
		{"/mcp status <name>", "Show MCP server health details"},
		{"/mcp tools <name>", "List tools exposed by an MCP server"},
		{"/mcp logs <name>", "Tail an MCP server's stderr log"},
		{"/mcp restart <name>", "Reconnect one MCP server process"},
		{"/skills", "List resolved skills (builtin, user, project) and load warnings"},
		{"/skills <name>", "Show one skill's scope, path, trust, and description"},
		{"/ollama [status|models|ps|pull <model>]", "Local Ollama status, models, and management"},
		{"/transcript", "Open the current session transcript"},
		{"/exit", "Quit packetcode"},
		{"/quit", "Quit packetcode"},
	}
)

type KeyHelp struct {
	Key  string
	Desc string
}
