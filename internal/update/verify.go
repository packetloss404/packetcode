package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"runtime"
	"strings"

	"golang.org/x/crypto/ssh"
)

// The same offline trust anchor as install.sh and install.ps1. Never accept
// keys from the release, the cache or project configuration.
const publicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMULvAQC8vJZe28vJOs/Cc64VyMjkSxuvFvRLzmFVPRC"
const (
	maxArchive    = 96 << 20
	maxExecutable = 192 << 20
)

var errSignature = errors.New("invalid PacketCode release signature")

// OpenSSH PROTOCOL.sshsig v1. scripts/release.py signs the exact manifest
// bytes with ssh-keygen -Y sign -n packetcode-vX.Y.Z (default SHA-512).
func verifySignature(pin, tag string, manifest, armored []byte) error {
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pin))
	if err != nil || key.Type() != ssh.KeyAlgoED25519 {
		return errSignature
	}
	block, rest := pem.Decode(armored)
	if block == nil || block.Type != "SSH SIGNATURE" || len(bytes.TrimSpace(rest)) != 0 || !bytes.HasPrefix(block.Bytes, []byte("SSHSIG")) {
		return errSignature
	}
	var envelope struct {
		Version                   uint32
		Key                       []byte
		Namespace, Reserved, Hash string
		Signature                 []byte
	}
	if ssh.Unmarshal(block.Bytes[6:], &envelope) != nil || envelope.Version != 1 ||
		!bytes.Equal(envelope.Key, key.Marshal()) || envelope.Namespace != "packetcode-"+tag ||
		envelope.Reserved != "" || envelope.Hash != "sha512" {
		return errSignature
	}
	var signature ssh.Signature
	if ssh.Unmarshal(envelope.Signature, &signature) != nil || len(signature.Rest) != 0 || signature.Format != key.Type() {
		return errSignature
	}
	sum := sha512.Sum512(manifest)
	payload := ssh.Marshal(struct {
		Namespace, Reserved, Hash string
		Digest                    []byte
	}{envelope.Namespace, "", envelope.Hash, sum[:]})
	if key.Verify(append([]byte("SSHSIG"), payload...), &signature) != nil {
		return errSignature
	}
	return nil
}

func archiveName(system, arch string) string {
	suffix := ".tar.gz"
	if system == "windows" {
		suffix = ".zip"
	}
	return "packetcode-" + system + "-" + arch + suffix
}

var checksumLine = regexp.MustCompile(`^([0-9a-f]{64})  ([a-z0-9.-]+)$`)
var commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)

func checksums(data []byte) (map[string]string, error) {
	expected := map[string]string{"build.json": ""}
	for _, system := range []string{"darwin", "linux", "windows"} {
		for _, arch := range []string{"amd64", "arm64"} {
			expected[archiveName(system, arch)] = ""
		}
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		m := checksumLine.FindStringSubmatch(line)
		if m == nil {
			return nil, errors.New("malformed release checksums")
		}
		if prev, ok := expected[m[2]]; !ok || prev != "" {
			return nil, errors.New("unexpected or duplicate release checksum")
		}
		expected[m[2]] = m[1]
	}
	for _, sum := range expected {
		if sum == "" {
			return nil, errors.New("incomplete release checksums")
		}
	}
	return expected, nil
}

func (c *Client) download(ctx context.Context, tag string) ([]byte, string, error) {
	base := downloadURL + tag + "/"
	manifest, err := c.get(ctx, base+"checksums.txt", 16<<10)
	if err != nil {
		return nil, "", err
	}
	sig, err := c.get(ctx, base+"checksums.txt.sig", 8<<10)
	if err != nil {
		return nil, "", err
	}
	if err = verifySignature(c.key, tag, manifest, sig); err != nil {
		return nil, "", err
	}
	sums, err := checksums(manifest)
	if err != nil {
		return nil, "", err
	}
	verified := func(name string, limit int64) ([]byte, error) {
		if sums[name] == "" {
			return nil, errors.New("no signed release for this platform")
		}
		data, err := c.get(ctx, base+name, limit)
		if err != nil {
			return nil, err
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != sums[name] {
			return nil, fmt.Errorf("checksum mismatch for %s", name)
		}
		return data, nil
	}
	b, err := verified("build.json", 16<<10)
	if err != nil {
		return nil, "", err
	}
	var build struct{ Tag, Repository, Commit string }
	if json.Unmarshal(b, &build) != nil || build.Repository != repository || build.Tag != tag || !commitID.MatchString(build.Commit) {
		return nil, "", errors.New("signed build metadata does not match this release")
	}
	data, err := verified(archiveName(runtime.GOOS, runtime.GOARCH), maxArchive)
	return data, build.Commit, err
}

// Extract only a single regular top-level executable to a caller-owned file.
// No archive pathname is ever used as a filesystem destination.
func extract(data []byte, windows bool, out io.Writer) error {
	name := "packetcode"
	if windows {
		name += ".exe"
	}
	found := false
	budget := int64(maxExecutable)
	member := func(filename string, size int64, regular bool, src io.Reader) error {
		if !regular || path.Base(filename) != filename || strings.ContainsAny(filename, "\\:") ||
			size < 0 || size > budget {
			return errors.New("invalid release archive entry")
		}
		budget -= size
		if filename != name {
			return nil
		}
		if found || size == 0 {
			return errors.New("duplicate or empty PacketCode executable")
		}
		found = true
		n, err := io.Copy(out, io.LimitReader(src, size+1))
		if err != nil {
			return err
		}
		if n != size {
			return errors.New("invalid executable size")
		}
		return nil
	}
	if windows {
		z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return err
		}
		for _, f := range z.File {
			src, err := f.Open()
			if err != nil {
				return err
			}
			err = member(f.Name, int64(f.UncompressedSize64), f.Mode().IsRegular(), src)
			_ = src.Close()
			if err != nil {
				return err
			}
		}
	} else {
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return err
		}
		defer gz.Close()
		tr := tar.NewReader(io.LimitReader(gz, maxExecutable+(1<<20)))
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			if err = member(h.Name, h.Size, h.Typeflag == tar.TypeReg, tr); err != nil {
				return err
			}
		}
	}
	if !found {
		return errors.New("release archive contains no PacketCode executable")
	}
	return nil
}
