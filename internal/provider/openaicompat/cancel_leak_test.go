package openaicompat

import (
	"context"
	"io"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestParseSSE_CancelledConsumerDoesNotStrandTheParser(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		guard, sctx := provider.NewStallGuard(ctx, provider.DefaultStallTimeout)
		events := make(chan provider.StreamEvent, 8)

		// One frame for the consumer, enough to fill the buffer, then a blocked send.
		const frame = `data: {"choices":[{"index":0,"delta":{"content":"chunk"}}]}` + "\n\n"
		body := io.NopCloser(strings.NewReader(strings.Repeat(frame, cap(events)+2) + "data: [DONE]\n\n"))
		returned := false
		go func() {
			(&Client{}).parseSSE(ctx, sctx, guard, body, events, nil, nil)
			returned = true
		}()

		first, ok := <-events
		require.True(t, ok, "parser closed the stream before the first event")
		require.Equal(t, provider.EventTextDelta, first.Type)
		require.Equal(t, "chunk", first.TextDelta)

		// The in-memory body cannot block. Only sending to the full channel can.
		synctest.Wait()
		require.Len(t, events, cap(events))
		require.False(t, returned, "parser exited before cancellation")

		cancel()
		synctest.Wait()
		if !returned {
			t.Error("parser stayed blocked after cancellation without a consumer")
			// Only after failing the test, release the sender so synctest can exit.
			for range events {
			}
		}
	})
}
