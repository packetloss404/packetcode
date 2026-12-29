package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

const testCommit = "262f9b775a398a11b39abad298a48951f896e9b8"

// A copy of the test executable plays the new binary during both probes, and
// a session that is still open during a later update.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "--wait" {
		fmt.Println("running")
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("packetcode 0.9.1 (" + testCommit + ")")
		return
	}
	os.Exit(m.Run())
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "v0.9.1", name))
	require.NoError(t, err)
	return b
}

func TestPinnedRelease(t *testing.T) {
	for _, installer := range []string{"install.sh", "install.ps1"} {
		b, err := os.ReadFile(filepath.Join("..", "..", installer))
		require.NoError(t, err)
		require.Contains(t, string(b), "RELEASE_KEY='"+publicKey+"'")
	}
	manifest, sig := fixture(t, "checksums.txt"), fixture(t, "checksums.txt.sig")
	require.NoError(t, verifySignature(publicKey, "v0.9.1", manifest, sig))
	require.ErrorIs(t, verifySignature(publicKey, "v0.9.2", manifest, sig), errSignature)
	require.ErrorIs(t, verifySignature(publicKey, "v0.9.1", manifest, []byte("wrong")), errSignature)
	require.ErrorIs(t, verifySignature(publicKey, "v0.9.1", manifest[1:], sig), errSignature)
	_, err := checksums(append(manifest, manifest...))
	require.Error(t, err)
	_, err = checksums(bytes.ReplaceAll(manifest, []byte("build.json"), []byte("../bad")))
	require.Error(t, err)
	_, err = checksums(manifest[bytes.IndexByte(manifest, '\n')+1:])
	require.Error(t, err)
}

func testArchive(t *testing.T, windows bool, body []byte, names ...string) []byte {
	t.Helper()
	var out bytes.Buffer
	if windows {
		z := zip.NewWriter(&out)
		for _, name := range names {
			h := &zip.FileHeader{Name: name, Method: zip.Store}
			if name == "link" {
				h.Name = "packetcode.exe"
				h.SetMode(os.ModeSymlink | 0777)
			}
			w, err := z.CreateHeader(h)
			require.NoError(t, err)
			_, err = w.Write(body)
			require.NoError(t, err)
		}
		require.NoError(t, z.Close())
	} else {
		gz, err := gzip.NewWriterLevel(&out, gzip.NoCompression)
		require.NoError(t, err)
		w := tar.NewWriter(gz)
		for _, name := range names {
			h := &tar.Header{Name: name, Mode: 0755, Size: int64(len(body))}
			if name == "link" {
				h.Name = "packetcode"
				h.Typeflag = tar.TypeSymlink
				h.Size = 0
				h.Linkname = "other"
				require.NoError(t, w.WriteHeader(h))
				continue
			}
			require.NoError(t, w.WriteHeader(h))
			_, err = w.Write(body)
			require.NoError(t, err)
		}
		require.NoError(t, w.Close())
		require.NoError(t, gz.Close())
	}
	return out.Bytes()
}

func TestArchiveBoundaries(t *testing.T) {
	for _, windows := range []bool{true, false} {
		name := "packetcode"
		if windows {
			name += ".exe"
		}
		for _, names := range [][]string{{"README.md", name}, {"README.md"}, {"link"}, {name, name}, {"../escape", name}, {"dir\\" + name, name}} {
			var out bytes.Buffer
			err := extract(testArchive(t, windows, []byte("binary"), names...), windows, &out)
			if names[0] == "README.md" && len(names) == 2 {
				require.NoError(t, err)
				require.Equal(t, "binary", out.String())
			} else {
				require.Error(t, err)
			}
		}
	}
}

func testTarget(t *testing.T) *Client {
	t.Helper()
	c := New("0.9.0", t.TempDir())
	c.target = filepath.Join(t.TempDir(), "packetcode")
	if runtime.GOOS == "windows" {
		c.target += ".exe"
	}
	require.NoError(t, os.WriteFile(c.target, []byte("previous"), 0755))
	var err error
	c.original, err = os.Stat(c.target)
	require.NoError(t, err)
	return c
}

func mockRelease(t *testing.T, c *Client, assets map[string][]byte) {
	t.Helper()
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		require.Empty(t, r.Header.Get("Authorization"))
		base := downloadURL + "v0.9.1/"
		require.True(t, strings.HasPrefix(r.URL.String(), base))
		data, ok := assets[strings.TrimPrefix(r.URL.String(), base)]
		if !ok {
			return response(404, "missing"), nil
		}
		return response(200, string(data)), nil
	})
}

func TestVerificationFailsBeforeReplacement(t *testing.T) {
	name := archiveName(runtime.GOOS, runtime.GOARCH)
	for _, bad := range []string{"checksums.txt.sig", "checksums.txt", "build.json", name} {
		c := testTarget(t)
		assets := map[string][]byte{"checksums.txt.sig": fixture(t, "checksums.txt.sig"), "checksums.txt": fixture(t, "checksums.txt"), "build.json": fixture(t, "build.json")}
		assets[bad] = []byte("tampered")
		mockRelease(t, c, assets)
		err := c.Install(t.Context(), Release{Tag: "v0.9.1"})
		require.Error(t, err)
		got, err := os.ReadFile(c.target)
		require.NoError(t, err)
		require.Equal(t, "previous", string(got))
		require.NoFileExists(t, c.target+".previous")
	}
}

func TestSignedInstallAndStaleProcess(t *testing.T) {
	c := testTarget(t)
	exe, err := os.Executable()
	require.NoError(t, err)
	body, err := os.ReadFile(exe)
	require.NoError(t, err)
	archive := testArchive(t, runtime.GOOS == "windows", body, filepath.Base(c.target))
	name := archiveName(runtime.GOOS, runtime.GOARCH)
	manifest := fixture(t, "checksums.txt")
	sums, err := checksums(manifest)
	require.NoError(t, err)
	manifest = bytes.Replace(manifest, []byte(sums[name]), []byte(fmt.Sprintf("%x", sha256.Sum256(archive))), 1)
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(priv)
	require.NoError(t, err)
	c.key = string(ssh.MarshalAuthorizedKey(signer.PublicKey()))
	h := sha512.Sum512(manifest)
	payload := ssh.Marshal(struct {
		Namespace, Reserved, Hash string
		Digest                    []byte
	}{"packetcode-v0.9.1", "", "sha512", h[:]})
	sig, err := signer.Sign(rand.Reader, append([]byte("SSHSIG"), payload...))
	require.NoError(t, err)
	raw := ssh.Marshal(struct {
		Version                   uint32
		Key                       []byte
		Namespace, Reserved, Hash string
		Signature                 []byte
	}{1, signer.PublicKey().Marshal(), "packetcode-v0.9.1", "", "sha512", ssh.Marshal(sig)})
	armor := pem.EncodeToMemory(&pem.Block{Type: "SSH SIGNATURE", Bytes: append([]byte("SSHSIG"), raw...)})
	mockRelease(t, c, map[string][]byte{"checksums.txt": manifest, "checksums.txt.sig": armor, "build.json": fixture(t, "build.json"), name: archive})
	r := Release{Tag: "v0.9.1"}
	require.NoError(t, c.Install(t.Context(), r))
	got, err := os.ReadFile(c.target + ".previous")
	require.NoError(t, err)
	require.Equal(t, "previous", string(got))
	require.ErrorContains(t, c.Install(t.Context(), r), "installation changed")
}

func TestFailedReplacementRestoresOldBinary(t *testing.T) {
	for _, missing := range []bool{true, false} {
		c := testTarget(t)
		dir := filepath.Join(filepath.Dir(c.target), "staging")
		require.NoError(t, os.Mkdir(dir, 0700))
		next := filepath.Join(dir, "new")
		if !missing {
			require.NoError(t, os.WriteFile(next, []byte("broken"), 0755))
		}
		err := replace(c.target, next, func() error { return errors.New("bad version") })
		require.Error(t, err)
		got, err := os.ReadFile(c.target)
		require.NoError(t, err)
		require.Equal(t, "previous", string(got))
	}
}

// Each restarted session keeps its predecessor running, so by the second
// update the .previous file is a running executable. Run this on Windows too:
// only there does the system refuse to replace it.
func TestRepeatUpdatesWhileOldCopiesRun(t *testing.T) {
	c := testTarget(t)
	exe, err := os.Executable()
	require.NoError(t, err)
	body, err := os.ReadFile(exe)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(c.target, body, 0755))
	staging := filepath.Join(filepath.Dir(c.target), "staging")
	require.NoError(t, os.Mkdir(staging, 0700))
	for range 3 {
		cmd := exec.Command(c.target, "--wait")
		stdin, err := cmd.StdinPipe()
		require.NoError(t, err)
		stdout, err := cmd.StdoutPipe()
		require.NoError(t, err)
		require.NoError(t, cmd.Start())
		t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Wait() })
		_, err = io.ReadFull(stdout, make([]byte, len("running")))
		require.NoError(t, err)

		next := filepath.Join(staging, filepath.Base(c.target))
		require.NoError(t, os.WriteFile(next, body, 0755))
		require.NoError(t, replace(c.target, next, func() error { return nil }))
		require.FileExists(t, c.target)
		require.FileExists(t, c.target+".previous")
	}
}

// Stands in for Windows, which refuses to replace a running executable.
func TestBackupMovesARunningPreviousCopyAside(t *testing.T) {
	dir := t.TempDir()
	target, backup := filepath.Join(dir, "packetcode.exe"), filepath.Join(dir, "packetcode.exe.previous")
	write := func(path, text string) { require.NoError(t, os.WriteFile(path, []byte(text), 0755)) }
	read := func(path string) string {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		return string(b)
	}
	noReplace := func(from, to string) error {
		if _, err := os.Lstat(to); err == nil {
			return os.ErrPermission
		}
		return os.Rename(from, to)
	}
	write(target, "v2")
	write(backup, "v1")
	write(backup+"-123", "v0")
	write(backup+"-notes", "keep")
	require.NoError(t, moveToBackup(target, backup, noReplace))
	require.Equal(t, "v2", read(backup))
	require.NoFileExists(t, target)
	require.NoFileExists(t, backup+"-123")
	require.Equal(t, "keep", read(backup+"-notes"))
	aside, err := filepath.Glob(backup + "-[0-9]*")
	require.NoError(t, err)
	require.Len(t, aside, 1)
	require.Equal(t, "v1", read(aside[0]))

	// A folder that really is read-only leaves everything where it was.
	write(target, "v3")
	denied := func(string, string) error { return os.ErrPermission }
	require.ErrorIs(t, moveToBackup(target, backup, denied), os.ErrPermission)
	require.Equal(t, "v3", read(target))
	require.Equal(t, "v2", read(backup))

	// So does a target which cannot be moved.
	stuck := func(from, to string) error {
		if from == target {
			return os.ErrPermission
		}
		return os.Rename(from, to)
	}
	require.ErrorIs(t, moveToBackup(target, backup, stuck), os.ErrPermission)
	require.Equal(t, "v3", read(target))
	require.Equal(t, "v2", read(backup))
}
