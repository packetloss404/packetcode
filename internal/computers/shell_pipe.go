package computers

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"sync/atomic"
	"time"

	"github.com/packetcode/packetcode/internal/procrun"
)

// ShellCommand owns the combined output pipe. Giving os/exec an io.Writer
// lets WaitDelay close the pipe while a slow filter is processing a chunk,
// dropping the end of a successful build. Distinguish a blocked pipe read
// from an active write so inherited descriptors cannot stall ordinary exit.
type ShellCommand struct {
	*exec.Cmd
	reader  *os.File
	reading atomic.Int64
	drained chan error
}

func startShell(cmd *exec.Cmd, group *procrun.Group, dst io.Writer) (*ShellCommand, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = writer, writer
	if group != nil {
		err = group.Start(cmd)
	} else {
		err = cmd.Start()
	}
	_ = writer.Close()
	if err != nil {
		_ = reader.Close()
		return nil, err
	}
	if dst == nil {
		dst = io.Discard
	}
	s := &ShellCommand{Cmd: cmd, reader: reader, drained: make(chan error, 1)}
	go func() { s.drained <- s.copyOutput(dst) }()
	return s, nil
}

func (s *ShellCommand) copyOutput(dst io.Writer) error {
	defer s.reader.Close()
	buf := make([]byte, 32<<10)
	for seq := int64(1); ; seq++ {
		s.reading.Store(seq)
		n, err := s.reader.Read(buf)
		s.reading.Store(0)
		if n > 0 {
			wrote, writeErr := dst.Write(buf[:n])
			if writeErr != nil {
				return writeErr
			}
			if wrote != n {
				return io.ErrShortWrite
			}
		}
		if errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (s *ShellCommand) Wait() error {
	err := s.Cmd.Wait()
	// Give an idle descriptor one grace interval. A noisy descendant can
	// also keep a pipe open indefinitely, so allow a finite drain period.
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	previous := s.reading.Load()
	for {
		select {
		case copyErr := <-s.drained:
			if err != nil {
				return err
			}
			return copyErr
		case <-tick.C:
			now := s.reading.Load()
			if now != 0 && now == previous {
				_ = s.reader.Close()
			}
			previous = now
		case <-deadline.C:
			_ = s.reader.Close()
		}
	}
}
