package jobs

import (
	"strings"
	"testing"

	"github.com/packetcode/packetcode/internal/provider"
)

// Job state and token counts can change between transcript writes.
func BenchmarkRefreshJobStatus(b *testing.B) {
	m := New()
	m.Resize(100, 28)
	msgs := make([]provider.Message, 100)
	for i := range msgs {
		msgs[i] = provider.Message{Role: provider.RoleAssistant, Content: strings.Repeat("reviewing changes ", 10)}
	}
	snap := fakeSnap()
	m.Show(snap, msgs)
	b.ReportAllocs()
	for b.Loop() {
		snap.Seq++
		snap.Tokens.Input++
		m.RefreshJob(snap, msgs)
	}
}
