package app

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// These arguments can include private text and single-use confirmations.
// Neither file completion nor Up/Down recall applies to them.
func literalCommandInput(cmd string, args []string) bool {
	// A rejected interval command must not leak its body into recall either.
	for cmd == "loop" && len(args) > 0 {
		if _, err := time.ParseDuration(args[0]); err == nil {
			args = args[1:]
		}
		if len(args) == 0 || !strings.HasPrefix(args[0], "/") {
			return false
		}
		cmd, args = strings.TrimPrefix(args[0], "/"), args[1:]
	}
	return cmd == "evidence" || cmd == "repo-review" || cmd == "answer" || cmd == "image" ||
		(cmd == "ollama" && len(args) > 0 && (strings.EqualFold(args[0], "remove") || strings.EqualFold(args[0], "cancel"))) ||
		((cmd == "workflows" || cmd == "workflow") && len(args) > 0 &&
			(strings.EqualFold(args[0], "confirm") || strings.EqualFold(args[0], "recover"))) ||
		(cmd == "plan" && len(args) > 0 && args[0] == "verify") ||
		(cmd == "mcp" && len(args) > 1 && (args[0] == "select" || args[0] == "budget")) ||
		(cmd == "permissions" && len(args) > 1 && args[0] == "explain")
}

// handleSlashCommand dispatches a parsed slash command from the input
// line. Returns the tea.Model / tea.Cmd pair so the caller can thread
// it back through Update.
//
// The jobs-manager guard is per-handler (each of the three jobs verbs
// checks `a.jobs == nil` itself) so the new non-jobs verbs still work
// when background agents are disabled.
func (a *App) handleSlashCommand(cmd string, args []string, original string) (tea.Model, tea.Cmd) {
	a.input.Reset()

	// Extra text must not accidentally discard work or undo an edit.
	if len(args) > 0 {
		switch cmd {
		case "exit", "quit", "clear", "undo", "context":
			a.conversation.AppendSystem("usage: /" + cmd)
			return a, nil
		}
	}

	switch cmd {
	case "update":
		return a.handleUpdate(args)
	case "image":
		return a.handleImage(slashCommandArguments(original, cmd))
	case "map":
		return a.handleRepoMap(args)
	case "goal":
		return a.handleGoal(args)
	case "btw":
		return a.handleBTW(slashCommandArguments(original, cmd))
	case "shell":
		return a.handleShell(args)
	case "worktree":
		return a.handleWorktree(args)
	case "fork":
		return a.handleFork(args)
	case "steer":
		a.steerTurn(slashCommandArguments(original, cmd))
		return a, nil
	case "diff":
		return a.handleDiffCommand(args)
	case "evidence", "repo-review":
		return a.handleSourceCommand(cmd, args, original)
	case "review":
		return a.handleReviewCommand(args)
	case "spawn":
		return a.spawnParsed(parseSpawnOptions(args, original))
	case "agents":
		return a.handleAgentsCommand(args)
	case "jobs":
		return a.handleJobsCommand(args)
	case "computers":
		return a.handleComputersCommand(args)
	case "cancel":
		return a.handleCancelCommand(args)
	case "provider", "providers":
		return a.handleProviderCommand(args)
	case "model", "models":
		return a.handleModelCommand(args)
	case "reasoning":
		return a.handleReasoningCommand(args)
	case "verbose":
		return a.handleVerboseCommand(args)
	case "effort":
		return a.handleEffortCommand(args)
	case "sessions":
		return a.handleSessionsCommand(args)
	case "new":
		return a.handleNewCommand(args)
	case "instructions":
		return a.handleInstructionsCommand(args)
	case "skills":
		return a.handleSkillsCommand(args)
	case "resume":
		return a.handleResumeCommand(args)
	case "queue":
		return a.handleQueueCommand(args, original)
	case "answer":
		return a.handleAnswerCommand(slashCommandArguments(original, cmd))
	case "rewind":
		return a.handleRewind(args)
	case "undo":
		return a.handleUndoCommand(args)
	case "compact":
		return a.handleCompactCommand(args)
	case "context":
		return a.handleContext()
	case "stats":
		return a.handleStats(args)
	case "limits":
		return a.handleLimits(args)
	case "cost":
		return a.handleCostCommand(args)
	case "trust":
		return a.handleTrustCommand(args)
	case "permissions":
		return a.handlePermissionsCommand(args, original)
	case "help":
		return a.handleHelpCommand(args)
	case "clear":
		return a.handleClearCommand(args)
	case "statusline":
		return a.handleStatusLineCommand(args)
	case "mcp":
		return a.handleMCPCommand(args)
	case "ollama":
		return a.handleOllamaCommand(args)
	case "plan":
		return a.handlePlanCommand(args, original)
	case "loop":
		return a.handleLoopCommand(args)
	case "workflows", "workflow":
		return a.handleWorkflowCommand(args)
	case "transcript":
		return a.handleTranscriptCommand(args)
	case "exit", "quit":
		a.cancelOllamaPull()
		return a, tea.Quit
	}
	if custom, ok := a.slashRegistry().Lookup(cmd); ok && !custom.Builtin {
		return a.startCustomCommand(custom, original, cmd)
	}
	a.conversation.AppendSystem(unknownSlashCommandMessage(original))
	return a, nil
}

func (a *App) startCustomCommand(custom SlashCommand, original, cmd string) (tea.Model, tea.Cmd) {
	opt := a.prepareCustomCommand(custom, original, cmd)
	if a.streaming {
		a.queueTurn(opt)
		return a, nil
	}
	return a.startTurnWith(opt)
}

// prepareCustomCommand is shared by direct submissions and queue edits.
// A markdown command body is a prompt the user wrote: @-mentions in it
// resolve, and the transcript shows the expansion. A skill body is up to
// MaxBodyBytes and, for a project skill, untrusted repository content, so it
// is marked authored-elsewhere and only the arguments the user typed are
// scanned for mentions. Both pass the typed arguments through to the turn.
func (a *App) prepareCustomCommand(custom SlashCommand, original, cmd string) turnOptions {
	args := slashCommandArguments(original, cmd)
	typed := args
	opt := turnOptions{emitUser: true, invocation: original}
	if custom.Skill {
		opt.authored = true
		// Mentions resolve over the arguments alone. expandFileMentions
		// prepends what it finds, so the files land between the closing
		// </skill> marker and the user's words -- outside the untrusted label,
		// in the position the user's own message occupies.
		if !a.deps.RemoteWorkspace {
			expandedArgs, files := expandFileMentions(args, a.deps.WorkingDir)
			if len(files) > 0 {
				args = expandedArgs
				opt.attached = files
			}
		}
		opt.display = strings.TrimSpace(original)
	}
	opt.text = custom.expand(typed, args)
	if !custom.Skill {
		opt.display = opt.text
	}
	if custom.Skill {
		// Carry consent with its turn through queueing and auto-compaction.
		// Applying it here would widen an unrelated turn already running.
		if s, ok := a.skillsRegistry().Lookup(custom.Name); ok {
			opt.skillGrant = &s
		}
	}
	return opt
}

func (a *App) slashRegistry() *SlashCommandRegistry {
	if a == nil || a.slashCommands == nil {
		return NewBuiltinSlashRegistry()
	}
	return a.slashCommands
}

func (a *App) slashHelpRows() []KeyHelp {
	return a.slashRegistry().HelpRows()
}

func unknownSlashCommandMessage(text string) string {
	name, _, ok := parseSlashCommandFields(text)
	if !ok || name == "" {
		return `empty slash command; type // to send a prompt that starts with "/"`
	}
	return fmt.Sprintf("unknown slash command /%s; type //%s to send it as a prompt", name, name)
}
