package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/packetcode/packetcode/internal/filelock"
)

var ErrPermission = errors.New("the installation directory is not writable. Run packetcode update with administrator permission or install in a user-owned directory")

func (c *Client) Executable() string { return c.target }

func (c *Client) Install(ctx context.Context, release Release) error {
	if !c.Newer(release.Tag) || release.Draft || release.Prerelease {
		return errors.New("only a newer stable release can be installed")
	}
	if c.original == nil || !c.original.Mode().IsRegular() || !filepath.IsAbs(c.target) {
		return errors.New("cannot identify the running executable")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	dir, err := os.MkdirTemp(filepath.Dir(c.target), ".packetcode-update-")
	if err != nil {
		return installError(err)
	}
	defer os.RemoveAll(dir)
	archive, commit, err := c.download(ctx, release.Tag)
	if err != nil {
		return err
	}
	exe := "packetcode"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	staged := filepath.Join(dir, exe)
	f, err := os.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	err = extract(archive, runtime.GOOS == "windows", f)
	if err == nil {
		err = f.Chmod(0755)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return fmt.Errorf("staging release: %w", errors.Join(err, closeErr))
	}
	expected := "packetcode " + strings.TrimPrefix(release.Tag, "v") + " (" + commit + ")"
	if err = probe(ctx, staged, expected); err != nil {
		return err
	}

	// Serialize only the swap. A second terminal can finish downloading
	// after a different release has replaced the executable it started from.
	lock, err := os.OpenFile(c.target+".update.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return installError(err)
	}
	defer lock.Close()
	if err = filelock.TryExclusive(lock); err != nil {
		return fmt.Errorf("cannot lock installation: %w", err)
	}
	current, err := os.Lstat(c.target)
	if err != nil || !os.SameFile(current, c.original) {
		return errors.New("installation changed during this session. Restart PacketCode before updating")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// Once the swap starts, finish verification or rollback even on Ctrl+C.
	return replace(c.target, staged, func() error {
		return probe(context.Background(), c.target, expected)
	})
}

func installError(err error) error {
	if errors.Is(err, os.ErrPermission) {
		return ErrPermission
	}
	return err
}

// Only execute authenticated bytes. Do not start the TUI or touch user
// configuration while verifying the release identity.
func probe(ctx context.Context, exe, want string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--version")
	cmd.Dir = filepath.Dir(exe)
	cmd.Env = []string{}
	if runtime.GOOS == "windows" {
		cmd.Env = append(cmd.Env, "SystemRoot="+os.Getenv("SystemRoot"))
	}
	b, err := cmd.Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || strings.TrimSpace(string(b)) != want {
		return errors.New("release executable failed its version check")
	}
	return nil
}

// Windows cannot replace an executable while it runs, but it can rename one.
// After an update the old process waits on the restarted one, so the backup
// from that update is usually still running. Move it to a numbered name and
// remove those files in a later update, once nothing is running from them.
func moveToBackup(target, backup string, rename func(from, to string) error) error {
	entries, _ := os.ReadDir(filepath.Dir(backup))
	for _, entry := range entries {
		number, ok := strings.CutPrefix(entry.Name(), filepath.Base(backup)+"-")
		if _, err := strconv.ParseUint(number, 10, 64); ok && err == nil {
			_ = os.Remove(filepath.Join(filepath.Dir(backup), entry.Name()))
		}
	}
	err := rename(target, backup)
	if err == nil {
		return nil
	}
	aside := backup + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if rename(backup, aside) != nil {
		return err
	}
	if err = rename(target, backup); err != nil {
		_ = rename(aside, backup)
	}
	return err
}

// Retain the previous installation alongside the new one. Unix can swap
// atomically over a running executable. Windows must first move that image
// aside. Never remove the backup when either replacement or recovery fails.
func replace(target, staged string, verify func() error) error {
	backup := target + ".previous"
	if runtime.GOOS == "windows" {
		if err := moveToBackup(target, backup, os.Rename); err != nil {
			return fmt.Errorf("backing up executable: %w", installError(err))
		}
	} else {
		link := filepath.Join(filepath.Dir(staged), "previous")
		if err := os.Link(target, link); err != nil {
			return fmt.Errorf("backing up executable: %w", installError(err))
		}
		if err := os.Rename(link, backup); err != nil {
			return fmt.Errorf("saving backup: %w", err)
		}
	}
	err := os.Rename(staged, target)
	if err == nil {
		err = verify()
	} else if runtime.GOOS != "windows" {
		return fmt.Errorf("replacing executable: %w", err)
	}
	if err == nil {
		return nil
	}
	if restore := os.Rename(backup, target); restore != nil {
		return fmt.Errorf("update failed (%v). Restore the previous executable from %s: %w", err, backup, restore)
	}
	return fmt.Errorf("previous executable restored: %w", err)
}
