package welcome

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

var escapeSequence = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

func TestRenderInlineFitsAvailableSpace(t *testing.T) {
	for _, width := range []int{0, 9, 10, 22, 72, 85, 86, 120} {
		for height := 0; height <= 16; height++ {
			for _, version := range []string{"v-test", "multi\nline", strings.Repeat("x", 100)} {
				view := RenderInline(width, height, version)
				if view == "" {
					if width >= len(name) && height > 0 {
						t.Fatalf("missing wordmark for %dx%d", width, height)
					}
					continue
				}
				lines := strings.Split(view, "\n")
				if len(lines) > height {
					t.Fatalf("got %d lines for %dx%d", len(lines), width, height)
				}
				for _, line := range lines {
					if ansi.StringWidth(line) > width {
						t.Fatalf("line overflows %dx%d: %q", width, height, line)
					}
				}
			}
		}
	}
}

func TestRenderFixedCellSnapshots(t *testing.T) {
	for _, tc := range []struct {
		width, height int
		wantArt       bool
	}{{100, 30, true}, {120, 40, true}, {60, 20, false}} {
		// strconv.Itoa, not string(rune(...)): the latter turns 100 into "d"
		// and 30 into a raw control byte, producing unreadable subtest names.
		t.Run(strings.Join([]string{"cells", strconv.Itoa(tc.width), strconv.Itoa(tc.height)}, "-"), func(t *testing.T) {
			got := escapeSequence.ReplaceAllString(Render(tc.width, tc.height, "v-test"), "")
			lines := strings.Split(got, "\n")
			if len(lines) != tc.height {
				t.Fatalf("height = %d, want %d", len(lines), tc.height)
			}
			for i, line := range lines {
				if ansi.StringWidth(line) != tc.width {
					t.Fatalf("line %d width = %d, want %d", i, ansi.StringWidth(line), tc.width)
				}
			}
			if tc.wantArt != strings.Contains(got, "██████╗") {
				t.Fatalf("art presence = %v, want %v", strings.Contains(got, "██████╗"), tc.wantArt)
			}
			if !strings.Contains(got, "type a message below to begin · / for commands") {
				t.Fatal("missing stable welcome help")
			}
		})
	}
}
