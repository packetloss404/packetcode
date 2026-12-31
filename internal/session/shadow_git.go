package session

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/packetcode/packetcode/internal/redact"
)

type fileImage struct {
	mode    os.FileMode
	digest  [sha256.Size]byte
	exists  bool
	exclude exclusion
	data    []byte
}
type worktreeImages map[string]fileImage

func (images worktreeImages) excluded(name string) bool {
	for dir := filepath.Dir(name); dir != "."; dir = filepath.Dir(dir) {
		if images[dir].exclude != included {
			return true
		}
	}
	return false
}

func privateName(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(strings.ToLower(path)), "/") {
		if strings.HasPrefix(part, ".env.") || strings.HasPrefix(part, "id_ed25519") || strings.HasPrefix(part, "id_rsa") {
			return true
		}
		switch part {
		case ".git", ".env", ".ssh", ".aws", ".gnupg", ".packetcode", ".netrc", ".npmrc", "credentials", "credentials.json", "auth.json", "secrets.json":
			return true
		}
		switch filepath.Ext(part) {
		case ".pem", ".p12", ".key", ".pfx", ".keystore":
			return true
		}
	}
	return false
}

func (s *captureScope) private(name string, data []byte) bool {
	if s.filter.Replace(name, "") != name {
		return true
	}
	if len(data) == 0 {
		return false
	}
	text := string(data)
	return s.filter.Replace(text, "") != text || redact.Common(text) != text || (strings.Contains(text, "-----BEGIN ") && strings.Contains(text, "PRIVATE KEY-----"))
}

// shadowGit calls ls-files read-only in the project. All other Git commands
// run inside a fresh private bare repository with a clean environment.
// Never run add, checkout, shell filters, hooks, or user-defined aliases.
func shadowGit(ctx context.Context, dir string, input io.Reader, limit int, args ...string) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	options := []string{"--no-pager", "--no-optional-locks", "--literal-pathspecs", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull,
		"-c", "core.autocrlf=false", "-c", "core.longpaths=true", "-c", "core.symlinks=true", "-c", "core.quotepath=false", "-c", "gc.auto=0"}
	cmd := exec.CommandContext(ctx, "git", append(options, args...)...)
	cmd.Dir = dir
	cmd.Stdin = input
	cmd.WaitDelay = time.Second
	for _, v := range os.Environ() {
		key, _, _ := strings.Cut(v, "=")
		switch strings.ToUpper(key) {
		case "PATH", "SYSTEMROOT", "WINDIR", "TMP", "TEMP", "TMPDIR", "HOME", "USERPROFILE", "LOCALAPPDATA", "LANG":
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(out, int64(limit)+1))
	if err != nil || len(data) > limit {
		cancel()
	}
	wait := cmd.Wait()
	if err != nil || len(data) > limit {
		return nil, errors.New("checkpoint Git output limit exceeded")
	}
	if wait != nil {
		return nil, wait
	}
	return data, nil
}

func (s *captureScope) scan(ctx context.Context) (worktreeImages, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files := make(worktreeImages)
	remaining := int64(maxCheckpointBytes)
	// PACKETCODE_HOME can be a nonstandard directory in the project.
	privateDir := s.backups.base
	home := filepath.Dir(privateDir)
	if filepath.Base(privateDir) == "backups" && home != s.dir && pathWithinDir(s.dir, home) {
		privateDir = home
	}
	for _, ignored := range []bool{true, false} {
		args := []string{"ls-files", "-z", "--others", "--exclude-standard"}
		if ignored {
			args = append(args, "--ignored", "--directory")
		} else {
			args = append(args, "--cached")
		}
		output, err := shadowGit(ctx, s.dir, nil, 2<<20, args...)
		if err != nil {
			return nil, err
		}
		for _, raw := range strings.Split(string(output), "\x00") {
			if raw == "" {
				continue
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if len(files) >= maxCheckpointPaths {
				return nil, errCheckpointPaths
			}
			name := filepath.Clean(filepath.FromSlash(raw))
			if !filepath.IsLocal(name) || name == "." || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
				return nil, errors.New("invalid checkpoint path")
			}
			if ignored || privateName(name) || pathWithinDir(privateDir, filepath.Join(s.dir, name)) {
				reason := privatePath
				if ignored {
					reason = ignoredPath
				}
				files[name] = fileImage{exclude: reason}
				continue
			}
			info, err := root.Lstat(name)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() || info.Size() > maxCheckpointBytes || checkParents(root, name) != nil {
				reason := unsupportedPath
				if info.Size() > maxCheckpointBytes {
					reason = budgetPath
				}
				files[name] = fileImage{exclude: reason}
				continue
			}
			data, mode, err := readImage(root, name, remaining)
			if err != nil {
				return nil, err
			}
			remaining -= int64(len(data))
			files[name] = fileImage{mode: mode, digest: sha256.Sum256(data), exists: true, data: data}
		}
	}
	return files, nil
}

// Store changed before-images only. Numeric paths keep filenames and prompt
// text out of Git's command language. No commit or index in the user's repo
// is read or modified by this import.
func (b *shadowBatch) store(ctx context.Context, root string, data [][]byte) error {
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return errors.New("invalid checkpoint directory")
	}
	dir, err := os.MkdirTemp(root, "checkpoint-")
	if err != nil {
		return err
	}
	defer func() {
		if b.dir == "" {
			_ = os.RemoveAll(dir)
		}
	}()
	if _, err := shadowGit(ctx, dir, nil, 4096, "init", "--bare", "--quiet", "--template=", "--initial-branch=checkpoint", "."); err != nil {
		return err
	}
	var input bytes.Buffer
	fmt.Fprintf(&input, "commit refs/heads/checkpoint\ncommitter PacketCode <local@invalid> %d +0000\ndata 10\ncheckpoint\n", time.Now().Unix())
	for i, raw := range data {
		fmt.Fprintf(&input, "M 100644 inline %d\ndata %d\n", i, len(raw))
		input.Write(raw)
		input.WriteByte('\n')
	}
	input.WriteString("\ndone\n")
	if _, err := shadowGit(ctx, dir, &input, 4096, "fast-import", "--quiet", "--done"); err != nil {
		return err
	}
	err = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		stat, err := d.Info()
		if err != nil {
			return err
		}
		if stat.Mode().IsRegular() {
			b.size += int(stat.Size())
		}
		return nil
	})
	if err != nil {
		return err
	}
	b.dir = dir
	return nil
}

func (b *shadowBatch) load(ctx context.Context, limit int64) ([][]byte, error) {
	var objects bytes.Buffer
	count := 0
	for _, e := range b.edits {
		if e.preExisted {
			fmt.Fprintf(&objects, "refs/heads/checkpoint:%d\n", e.blob)
			count++
		}
	}
	if count == 0 {
		return nil, nil
	}
	output, err := shadowGit(ctx, b.dir, &objects, int(limit)+count*128, "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	result := make([][]byte, 0, count)
	for range count {
		header, body, ok := bytes.Cut(output, []byte{'\n'})
		fields := strings.Fields(string(header))
		if !ok || len(fields) != 3 || fields[1] != "blob" {
			return nil, errors.New("missing checkpoint blob")
		}
		n, err := strconv.Atoi(fields[2])
		if err != nil || n < 0 || n >= len(body) || body[n] != '\n' {
			return nil, errors.New("invalid checkpoint blob")
		}
		result = append(result, body[:n])
		output = body[n+1:]
	}
	return result, nil
}
