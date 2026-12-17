package app

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/instructions"
	"github.com/packetcode/packetcode/internal/session"
)

// A review is valid for one exact chain in this chat. Never persist a
// permission, inject repository text into history or re-expand its @mentions.
type instructionState struct {
	sessionID string
	scope     string
	digest    [sha256.Size]byte
	code      string
	active    bool
}

const instructionUsage = "usage: /instructions [review [relative-directory] | allow <code> | refresh | off]"

func (a *App) instructionWorkspace() (root, id string, err error) {
	if a.deps.RemoteWorkspace || a.deps.ComputerID != "" {
		return "", "", errors.New("AGENTS.md requires a local workspace")
	}
	cur := a.deps.Sessions.Current()
	root, err = session.CanonicalLocalRoot(a.deps.WorkingDir)
	if err != nil || cur == nil || session.ValidateWorkspace(cur, "", root) != nil {
		return "", "", errors.New("cannot verify this chat's local workspace")
	}
	return root, cur.ID, nil
}

func (a *App) announceInstructions() {
	root, _, err := a.instructionWorkspace()
	if err != nil {
		return
	}
	paths, err := instructions.Discover(root, instructions.DefaultScope(root))
	if err != nil {
		a.conversation.AppendSystem("AGENTS.md disabled — " + err.Error())
	} else if len(paths) > 0 {
		a.conversation.AppendSystem("Found project guidance in AGENTS.md. Use /instructions review to inspect it before enabling it for this chat.")
	}
}

func (a *App) clearInstructions() {
	if a.instructions.active {
		a.deps.SystemPrompt = a.agent.SetProjectGuidance("")
	}
	a.instructions = instructionState{}
}

func (a *App) revalidateInstructions() {
	if !a.instructions.active {
		return
	}
	root, id, err := a.instructionWorkspace()
	if err == nil && id == a.instructions.sessionID {
		snap, err := instructions.Read(root, a.instructions.scope, a.deps.Config.OutputFilter())
		if err == nil && snap.Digest == a.instructions.digest {
			return
		}
	}
	scope := a.instructions.scope
	a.clearInstructions()
	a.instructions.scope = scope
	a.conversation.AppendSystem("AGENTS.md changed or became unavailable. Guidance disabled. Use /instructions review to inspect it again.")
}

func (a *App) handleInstructionsCommand(args []string) (tea.Model, tea.Cmd) {
	if a.streaming {
		a.conversation.AppendSystem("Finish or cancel the current turn before reviewing project instructions.")
		return a, nil
	}
	if len(args) == 1 && args[0] == "off" {
		a.clearInstructions()
		a.conversation.AppendSystem("AGENTS.md guidance disabled. Tool permissions are unchanged.")
		return a, nil
	}
	root, id, err := a.instructionWorkspace()
	if err != nil {
		a.clearInstructions()
		a.conversation.AppendSystem("instructions: " + err.Error())
		return a, nil
	}
	scope := a.instructions.scope
	if scope == "" {
		scope = instructions.DefaultScope(root)
	}
	review := len(args) > 0 && args[0] == "review"
	allow := len(args) == 2 && args[0] == "allow"
	switch {
	case review:
		if len(args) > 1 {
			scope = strings.Join(args[1:], " ")
		}
	case allow, len(args) == 0, len(args) == 1 && args[0] == "refresh":
	default:
		a.conversation.AppendSystem(instructionUsage)
		return a, nil
	}
	filter := a.deps.Config.OutputFilter()
	snap, err := instructions.Read(root, scope, filter)
	if err != nil {
		a.clearInstructions()
		a.conversation.AppendSystem("AGENTS.md disabled — " + err.Error())
		return a, nil
	}
	if a.instructions.sessionID != "" && (a.instructions.sessionID != id || a.instructions.digest != snap.Digest) {
		a.clearInstructions()
		a.instructions.scope = snap.Scope
		a.conversation.AppendSystem("AGENTS.md or its scope changed. Previous approval cleared.")
	}
	if len(snap.Paths) == 0 {
		a.conversation.AppendSystem(fmt.Sprintf("No AGENTS.md files found from the workspace root through %q.", filter.Text(snap.Scope)))
		return a, nil
	}
	if allow {
		if a.agent == nil || id != a.instructions.sessionID || a.instructions.code == "" || args[1] != a.instructions.code {
			a.conversation.AppendSystem("Use /instructions review first, then enter the approval code shown after the files.")
			return a, nil
		}
		a.deps.SystemPrompt = a.agent.SetProjectGuidance(snap.Prompt)
		a.instructions.active = true
		a.instructions.code = ""
		a.conversation.AppendSystem("AGENTS.md enabled for foreground turns in this chat. Tool permissions are unchanged. Use /instructions off to disable.")
		return a, nil
	}
	var b strings.Builder
	status := "disabled"
	if a.instructions.active {
		status = "enabled for this chat"
	}
	fmt.Fprintf(&b, "AGENTS.md · %s · scope %q", status, filter.Text(snap.Scope))
	for _, path := range snap.Paths {
		fmt.Fprintf(&b, "\n  %q", filter.Text(path))
	}
	if review {
		b.WriteString("\n\n")
		b.WriteString(snap.Prompt)
		if !a.instructions.active {
			code := strings.ToLower(rand.Text()[:8])
			a.instructions = instructionState{sessionID: id, scope: snap.Scope, digest: snap.Digest, code: code}
			fmt.Fprintf(&b, "\n\nEnd of project guidance. To send this text with foreground requests in this chat, type /instructions allow %s", code)
		}
	}
	b.WriteString("\n" + instructionUsage)
	a.conversation.AppendSystem(b.String())
	return a, nil
}
