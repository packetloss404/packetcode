package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/packetcode/packetcode/internal/procrun"
)

const (
	runner      = "/usr/bin/bwrap"
	mountHandle = "packetcode-sandbox-mount"
)

// The loader runs before bwrap can clear its environment. Supply a small
// explicit environment even to the version check, and never look up the
// runner or the inner shell on a workspace-influenced PATH.
func runnerEnv() []string { return []string{"PATH=/usr/bin:/bin", "LANG=C"} }

func (p Profile) check() error {
	if os.Geteuid() == 0 {
		return errors.New("shell sandbox requires an unprivileged Linux account")
	}
	for _, path := range []string{"/", "/usr", "/usr/bin", runner} {
		info, err := os.Lstat(path)
		if err != nil {
			return errors.New("shell sandbox requires bubblewrap at " + runner)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		mode := info.Mode()
		if !ok || stat.Uid != 0 || mode.Perm()&0022 != 0 || mode&os.ModeSymlink != 0 ||
			(path != runner && !info.IsDir()) ||
			(path == runner && (!mode.IsRegular() || mode.Perm()&0111 == 0 || mode&(os.ModeSetuid|os.ModeSetgid) != 0)) {
			return errors.New("shell sandbox requires root-owned, non-setuid bubblewrap in a trusted system directory")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, runner, "--version")
	cmd.Dir, cmd.Env = "/", runnerEnv()
	buf := procrun.NewBoundedBuffer(128)
	cmd.Stdout = buf
	procrun.ConfigureTreeCancel(cmd)
	if err := cmd.Run(); err != nil || buf.Truncated() {
		return errors.New("could not verify the installed bubblewrap version")
	}
	return p.checkVersion(strings.TrimSpace(buf.String()))
}

// The read-only profile must never create mount destinations under the
// untrusted tree. Nested control mounts require the upstream symlink fix.
// https://github.com/containers/bubblewrap/security/advisories/GHSA-pxhw-h44j-8pfx
func (p Profile) checkVersion(output string) error {
	version, ok := strings.CutPrefix(output, "bubblewrap ")
	parts := strings.Split(version, ".")
	if !ok || len(parts) != 3 {
		return errors.New("unrecognized bubblewrap version")
	}
	var v [3]uint64
	for i, s := range parts {
		n, err := strconv.ParseUint(s, 10, 32)
		if err != nil {
			return errors.New("unrecognized bubblewrap version")
		}
		v[i] = n
	}
	if v[0] == 0 && v[1] < 12 {
		if p == WorkspaceWrite {
			return errors.New("workspace-write requires bubblewrap 0.12.0 or newer for safe control mounts")
		}
		if v[1] < 11 || v[2] == 0 {
			return errors.New("read-only requires bubblewrap 0.11.1 or newer")
		}
	}
	return nil
}

func (p Profile) wrap(cmd *exec.Cmd, root string) error {
	if cmd == nil || len(cmd.Args) != 3 || (cmd.Args[0] != "sh" && cmd.Args[0] != "/bin/sh") ||
		cmd.Args[1] != "-c" || strings.ContainsRune(cmd.Args[2], 0) || len(cmd.ExtraFiles) > 0 ||
		cmd.Stdin != nil || cmd.SysProcAttr != nil || cmd.Process != nil {
		return errors.New("sandbox requires a fresh local sh -c command without inherited input or descriptors")
	}
	dir, err := sandboxDir(root, cmd.Dir)
	if err != nil {
		return err
	}
	// Pin the real workspace without following any path component through
	// a replacement symlink. --bind-fd also checks the mounted identity.
	fd, err := unix.Openat2(unix.AT_FDCWD, root, &unix.OpenHow{
		Flags: unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return fmt.Errorf("sandbox cannot pin workspace with openat2: %w", err)
	}
	files := []*os.File{os.NewFile(uintptr(fd), mountHandle)}
	args := []string{
		runner, "--die-with-parent", "--new-session", "--unshare-user", "--disable-userns",
		"--unshare-pid", "--unshare-ipc", "--unshare-uts", "--unshare-net", "--unshare-cgroup",
		"--cap-drop", "ALL", "--clearenv",
		"--setenv", "PATH", "/usr/bin:/bin", "--setenv", "LANG", "C",
		"--setenv", "HOME", "/tmp/home", "--setenv", "TMPDIR", "/tmp",
		"--ro-bind", "/bin", "/bin", "--ro-bind", "/lib", "/lib",
		"--ro-bind", "/usr/bin", "/usr/bin", "--ro-bind", "/usr/lib", "/usr/lib",
	}
	for _, path := range []string{"/lib64", "/usr/lib64", "/usr/libexec", "/usr/share", "/usr/include"} {
		args = append(args, "--ro-bind-try", path, path)
	}
	args = append(args,
		"--proc", "/proc", "--dev", "/dev", "--perms", "0700", "--tmpfs", "/tmp",
		"--dir", "/tmp/home", "--dir", "/workspace", "--remount-ro", "/",
	)
	if p == WorkspaceWrite {
		args = append(args, "--bind-fd", "3", "/workspace")
		for _, name := range []string{".git", ".packetcode", ".github", ".agents", ".claude", ".codex", ".gemini", ".vscode"} {
			file, err := controlFile(fd, name)
			if err != nil {
				closeFiles(files)
				return err
			}
			if file != nil {
				args = append(args, "--ro-bind-fd", strconv.Itoa(3+len(files)), "/workspace/"+name)
				files = append(files, file)
			}
		}
	} else {
		// Keep this last. No mount or file creation may follow this bind.
		args = append(args, "--ro-bind-fd", "3", "/workspace")
	}
	cmd.Path, cmd.Dir, cmd.Env, cmd.ExtraFiles = runner, "/", runnerEnv(), files
	cmd.Args = append(args, "--chdir", dir, "--", "/bin/sh", "-c", cmd.Args[2])
	// The original command's PATH lookup no longer applies.
	cmd.Err = nil
	return nil
}

func controlFile(root int, name string) (*os.File, error) {
	fd, err := unix.Openat(root, name, unix.O_PATH|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("sandbox cannot pin %s: %w", name, err)
	}
	file := os.NewFile(uintptr(fd), mountHandle)
	info, err := file.Stat()
	if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
		_ = file.Close()
		return nil, fmt.Errorf("sandbox requires %s to be a real directory or regular file", name)
	}
	return file, nil
}

func sandboxDir(root, cwd string) (string, error) {
	if !filepath.IsAbs(root) || root != filepath.Clean(root) || !filepath.IsAbs(cwd) {
		return "", errors.New("sandbox needs an absolute real workspace and working directory")
	}
	switch root {
	case "/", "/home", "/opt", "/tmp", "/srv", "/var", "/var/tmp", "/root":
		return "", errors.New("sandbox requires a dedicated project directory")
	}
	for _, system := range []string{"/bin", "/boot", "/dev", "/etc", "/lib", "/lib64", "/proc", "/run", "/sbin", "/sys", "/usr"} {
		if within(system, root) {
			return "", errors.New("sandbox refuses a system directory as workspace")
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		if resolved, err := filepath.EvalSymlinks(home); err == nil && within(root, resolved) {
			return "", errors.New("sandbox refuses to expose the home directory as workspace")
		}
	}
	real, err := filepath.EvalSymlinks(cwd)
	if err != nil || !within(root, real) {
		return "", errors.New("sandbox working directory must resolve inside the project")
	}
	rel, _ := filepath.Rel(root, real)
	return filepath.Join("/workspace", rel), nil
}

func within(base, path string) bool {
	rel, err := filepath.Rel(base, path)
	return err == nil && filepath.IsLocal(rel)
}

func closeFiles(files []*os.File) {
	for _, f := range files {
		_ = f.Close()
	}
}

// Release closes only the parent's copies of the handles prepared by Wrap.
// Calling it after Start (including a failed Start) is safe for both modes.
func Release(cmd *exec.Cmd) {
	if cmd != nil && cmd.Path == runner && len(cmd.ExtraFiles) != 0 && cmd.ExtraFiles[0] != nil && cmd.ExtraFiles[0].Name() == mountHandle {
		closeFiles(cmd.ExtraFiles)
		cmd.ExtraFiles = nil
	}
}
