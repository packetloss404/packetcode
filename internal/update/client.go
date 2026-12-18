// Package update checks the public PacketCode release channel and installs
// explicitly requested, authenticated stable releases.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/packetcode/packetcode/internal/atomicfile"
	"github.com/packetcode/packetcode/internal/filelock"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

const (
	repository  = "packetloss404/packetcode"
	metadataURL = "https://api.github.com/repos/" + repository + "/releases/latest"
	downloadURL = "https://github.com/" + repository + "/releases/download/"
	Interval    = 24 * time.Hour
)

type Client struct {
	current  string
	home     string
	target   string
	original os.FileInfo
	http     *http.Client
	key      string
}

func New(version, home string) *Client {
	c := &Client{current: "v" + strings.TrimPrefix(version, "v"), home: home, key: publicKey,
		http: &http.Client{CheckRedirect: checkRedirect}}
	// Capture the real installation before any other session can update it.
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			c.target = resolved
			c.original, _ = os.Stat(resolved)
		}
	}
	return c
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) < 5 && req.URL.Scheme == "https" && req.URL.User == nil {
		switch req.URL.Host {
		case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
			return nil
		}
	}
	return errors.New("unexpected release redirect")
}

var stableTag = regexp.MustCompile(`^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

type Release struct {
	Tag        string `json:"tag_name"`
	Notes      string `json:"body"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

func (c *Client) AutomaticEnabled() bool {
	return stableTag.MatchString(c.current) && c.home != "" && os.Getenv("PACKETCODE_NO_UPDATE_CHECK") != "1"
}

func (c *Client) Newer(tag string) bool {
	prev, next := stableTag.FindStringSubmatch(c.current), stableTag.FindStringSubmatch(tag)
	if prev == nil || next == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		a, _ := strconv.Atoi(prev[i])
		b, _ := strconv.Atoi(next[i])
		if a != b {
			return b > a
		}
	}
	return false
}

func (c *Client) Status(r Release) string {
	if !stableTag.MatchString(c.current) {
		return "Latest stable release is " + r.Tag + ". Development builds cannot self-update."
	}
	if c.Newer(r.Tag) {
		return "PacketCode " + r.Tag + " available (installed " + c.current + ")"
	}
	return "PacketCode " + c.current + " is up to date (latest release " + r.Tag + ")"
}

// Always construct URLs locally. Never forward a GitHub token, provider
// credentials, session data or a workspace identifier. Signed CDN redirect
// URLs and remote response bodies must not appear in errors.
func (c *Client) get(ctx context.Context, url string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "PacketCode-Updater")
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot reach GitHub Releases")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub Releases returned HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > max {
		return nil, errors.New("release download exceeds the size limit")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil || int64(len(data)) > max {
		return nil, errors.New("incomplete or oversized release download")
	}
	return data, nil
}

func (c *Client) latest(ctx context.Context) (Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	data, err := c.get(ctx, metadataURL, 1<<20)
	if err != nil {
		return Release{}, err
	}
	var r Release
	if json.Unmarshal(data, &r) != nil || r.Draft || r.Prerelease || !stableTag.MatchString(r.Tag) {
		return Release{}, errors.New("GitHub did not return a stable PacketCode release")
	}
	r.Notes = strings.TrimSpace(strings.Map(func(ch rune) rune {
		if ch != '\n' && (unicode.IsControl(ch) || unicode.Is(unicode.Cf, ch)) {
			return -1
		}
		return ch
	}, terminaltext.Clean(r.Notes)))
	if notes := []rune(r.Notes); len(notes) > 4096 {
		r.Notes = string(notes[:4096]) + "…"
	}
	if r.Notes == "" {
		r.Notes = "No release notes were published."
	}
	return r, nil
}

type lastCheck struct {
	At  time.Time `json:"at"`
	Tag string    `json:"tag,omitempty"`
}

// Check returns only a tag from cache for automatic notifications. Explicit
// commands always fetch fresh metadata, including notes. Cache failures must
// never prevent a manual update or stall a second terminal.
func (c *Client) Check(ctx context.Context, automatic bool) (Release, error) {
	if automatic && !c.AutomaticEnabled() {
		return Release{}, nil
	}
	if c.home == "" {
		return c.latest(ctx)
	}
	cache := filepath.Join(c.home, "update-check.json")
	lock, err := os.OpenFile(cache+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err == nil {
		defer lock.Close()
		err = filelock.TryExclusive(lock)
	}
	if err != nil {
		if automatic {
			return Release{}, nil
		}
		return c.latest(ctx)
	}
	now := time.Now().UTC()
	if automatic {
		if info, e := os.Lstat(cache); e == nil && info.Mode().IsRegular() && info.Size() <= 1024 {
			var last lastCheck
			b, err := atomicfile.ReadFile(cache)
			if err == nil && json.Unmarshal(b, &last) == nil && !last.At.After(now) && now.Sub(last.At) < Interval {
				if stableTag.MatchString(last.Tag) {
					return Release{Tag: last.Tag}, nil
				}
				return Release{}, nil
			}
		}
	}
	r, err := c.latest(ctx)
	if ctx.Err() == nil && (automatic || err == nil) {
		// Cache unsuccessful automatic attempts too so offline users and
		// rate-limited hosts do not retry on every launch.
		b, _ := json.Marshal(lastCheck{At: now, Tag: r.Tag})
		_ = atomicfile.Write(cache, b, 0600, ".update-check-*.tmp")
	}
	return r, err
}
