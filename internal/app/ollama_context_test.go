package app

import (
	"fmt"
	"strings"
	"testing"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/ollama"
)

func TestApp_OllamaConfiguredContextDrivesMeterAndCompaction(t *testing.T) {
	r := newTestApp(t)
	p := ollama.NewWithOptions("", ollama.Options{NumCtx: 65536})
	r.reg.Register(p)
	if err := r.reg.SetActive("ollama", "qwen3-coder:30b"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= defaultCompactKeep; i++ {
		if err := r.sessions.AddMessage(provider.Message{Role: provider.RoleUser, Content: "history"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		used        int
		percent     int
		wantCompact bool
	}{
		{50000, 76, false},
		{53000, 80, true},
	} {
		if err := r.sessions.SetContextTokens(tt.used); err != nil {
			t.Fatal(err)
		}
		snapshot := r.app.statusLineSnapshot()
		if got := snapshot.ContextWindow; got.Max != 65536 || got.Used != tt.used || got.UsedPercentage != tt.percent {
			t.Fatalf("context snapshot = %+v, want %d/65536 (%d%%)", got, tt.used, tt.percent)
		}
		r.app.topbar.SetWidth(240)
		r.app.refreshTopBar()
		if view := r.app.topbar.View(); !strings.Contains(view, fmt.Sprintf("%d%%", tt.percent)) {
			t.Fatalf("top bar did not render %d%% context: %q", tt.percent, view)
		}
		if got := r.app.shouldAutoCompact("next"); got != tt.wantCompact {
			t.Fatalf("auto-compact at %d tokens = %v, want %v", tt.used, got, tt.wantCompact)
		}
	}
}
