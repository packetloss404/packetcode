package computers

import (
	"crypto/rand"
	_ "embed"
	"fmt"
	"io"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/packetcode/packetcode/internal/procrun"
)

//go:embed ssh_supervisor.py
var sshSupervisor string

// Use an absolute interpreter in isolated mode. Never import Python modules
// from the checkout or retry a command after a supervisor failure.
func supervisedSSHCommand(command string) string {
	script := `if [ -x /usr/bin/python3 ]; then
  exec /usr/bin/python3 -IS -c ` + shellQuote(sshSupervisor) + ` "$1"
else
  exec "${SHELL:-/bin/sh}" -c "$1" </dev/null
fi`
	return "exec /bin/sh -c " + shellQuote(script) + " packetcode " + shellQuote(command)
}

type sshCommand struct {
	*ssh.Session
	control io.WriteCloser
	proof   cancellationProof
}

// The supervisor merges command output on stdout. Forward ordinary stderr
// (including bootstrap diagnostics) until cancellation, then accept only an
// exact, bounded challenge response on the separate stderr stream.
type cancellationProof struct {
	mu     sync.Mutex
	output io.Writer
	reply  []byte
}

func (p *cancellationProof) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.output != nil {
		return p.output.Write(data)
	}
	const limit = 34
	p.reply = append(p.reply, data[:min(len(data), limit-len(p.reply))]...)
	return len(data), nil
}

func (c *sshCommand) cancelGroup(done <-chan error, deadline time.Time) *procrun.KillOutcome {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil
	}
	challenge := fmt.Sprintf("%x\n", token)
	c.proof.mu.Lock()
	c.proof.output = nil
	c.proof.mu.Unlock()
	go func() {
		_, _ = io.WriteString(c.control, challenge)
		_ = c.control.Close()
	}()
	select {
	case err := <-done:
		c.proof.mu.Lock()
		defer c.proof.mu.Unlock()
		if err == nil && string(c.proof.reply) == challenge {
			return &procrun.KillOutcome{Method: procrun.KillMethodSSHGroup, Confirmed: true}
		}
		return &procrun.KillOutcome{Method: procrun.KillMethodNone, Reason: "SSH ended without proof that the remote process group stopped"}
	case <-time.After(time.Until(deadline)):
		return nil
	}
}
