package app

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// handleSlashCommand dispatches a parsed slash command from the input
// line. Returns the tea.Model / tea.Cmd pair so the caller can thread
// it back through Update.
//
// The jobs-manager guard is per-handler (each of the three jobs verbs
// checks `a.jobs == nil` itself) so the new non-jobs verbs still work
// when background agents are disabled.
func (a *App) handleSlashCommand(cmd string, args []string, original string) (tea.Model, tea.Cmd) {
	a.input.Reset()

	switch cmd {
	case "spawn":
		return a.handleSpawnCommand(args)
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
	case "effort":
		return a.handleEffortCommand(args)
	case "sessions":
		return a.handleSessionsCommand(args)
	case "skills":
		return a.handleSkillsCommand(args)
	case "resume":
		return a.handleResumeCommand(args)
	case "queue":
		return a.handleQueueCommand(args)
	case "undo":
		return a.handleUndoCommand(args)
	case "compact":
		return a.handleCompactCommand(args)
	case "cost":
		return a.handleCostCommand(args)
	case "trust":
		return a.handleTrustCommand(args)
	case "permissions":
		return a.handlePermissionsCommand(args)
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
		return a.handlePlanCommand(args)
	case "loop":
		return a.handleLoopCommand(args)
	case "workflows", "workflow":
		return a.handleWorkflowCommand(args)
	case "transcript":
		return a.handleTranscriptCommand(args)
	case "exit", "quit":
		return a, tea.Quit
	}
	if custom, ok := a.slashRegistry().Lookup(cmd); ok && !custom.Builtin {
		return a.startCustomCommand(custom, original, cmd)
	}
	a.conversation.AppendSystem(unknownSlashCommandMessage(original))
	return a, nil
}

// startCustomCommand runs a markdown command or a skill.
//
// The two differ in one way that matters and one that only looks like it.
//
// What matters: a markdown command body is a prompt the user wrote, so it is
// their text and is treated as such -- @-mentions in it resolve, and the
// expansion is what the transcript shows, because seeing what was actually
// sent is the point of writing one. A skill body is neither theirs nor short.
// It is up to MaxBodyBytes, and for a project skill it is repository content
// carrying an untrusted label that @-mention expansion would hoist files above.
// So the body is marked authored-elsewhere, and only the arguments the user
// actually typed are scanned for mentions.
//
// What only looks like it: both accept arguments. The user typed them either
// way and they must reach the turn either way.
func (a *App) startCustomCommand(custom SlashCommand, original, cmd string) (tea.Model, tea.Cmd) {
	args := slashCommandArguments(original, cmd)
	opt := turnOptions{emitUser: true}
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
	opt.text = custom.Expand(args)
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
	if a.streaming {
		a.queueTurn(opt)
		return a, nil
	}
	return a.startTurnWith(opt)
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
