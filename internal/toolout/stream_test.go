package toolout

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestStreamRetainsCompletePagesWithinBudget(t *testing.T) {
	store := openStore(t, Options{Budget: 2 * InlineLimit, ExcerptLimit: 4096})
	text := "alpha\n" + strings.Repeat("foo界\n", 50000) + "last line\n"
	w := store.NewStream("execute_command")
	for pos := 0; pos < len(text); pos += 413 {
		_, err := io.WriteString(w, text[pos:min(pos+413, len(text))])
		require.NoError(t, err)
	}
	got, short := w.Finish()
	require.True(t, short)
	require.LessOrEqual(t, len(got), 4096)
	require.True(t, utf8.ValidString(got))
	require.True(t, strings.HasPrefix(got, "alpha\n"))
	require.True(t, strings.HasSuffix(got, "last line\n"))
	handle := handlePattern.FindString(got)
	require.NotEmpty(t, handle)
	require.Equal(t, text, readAll(t, store, handle))

	another := store.NewStream("execute_command")
	_, err := io.WriteString(another, text)
	require.NoError(t, err)
	got, _ = another.Finish()
	_, ok := store.Read(handle, 0, 10)
	require.False(t, ok, "oldest spilled file must be evicted")
	handle = handlePattern.FindString(got)
	require.Equal(t, text, readAll(t, store, handle))
	store.Reset()
	_, ok = store.Read(handle, 0, 10)
	require.False(t, ok, "handles cannot cross session transitions")
	require.Zero(t, store.used)
}

func TestStreamOverflowAndResetNeverPublishPartialOutput(t *testing.T) {
	for _, mode := range []string{"overflow", "reset", "closed", "nil"} {
		t.Run(mode, func(t *testing.T) {
			var store *Store
			if mode != "nil" {
				store = openStore(t, Options{Budget: 2 * InlineLimit})
			}
			w := store.NewStream("execute_command")
			_, err := io.WriteString(w, strings.Repeat("a", InlineLimit+1))
			require.NoError(t, err)
			switch mode {
			case "overflow":
				_, err = w.Write(bytes.Repeat([]byte("b"), 4*InlineLimit))
				require.NoError(t, err)
			case "reset":
				store.Reset()
			case "closed":
				// A canceled writer finishes before the runtime closes its directory.
				store.Reset()
				_, err = w.Write([]byte("cancelled"))
				require.NoError(t, err)
				require.NoError(t, store.Close())
			}
			_, err = io.WriteString(w, "final result")
			require.NoError(t, err)
			got, short := w.Finish()
			require.True(t, short)
			require.Contains(t, got, "not retained")
			require.True(t, strings.HasSuffix(got, "final result"))
			require.Empty(t, handlePattern.FindString(got))
			if store != nil && mode != "closed" {
				require.Zero(t, store.used)
				files, err := os.ReadDir(store.Dir())
				require.NoError(t, err)
				require.Empty(t, files)
			}
		})
	}
}

func TestWindowRollsAndPagesByAbsoluteOffset(t *testing.T) {
	var w Window
	require.True(t, w.Page(0, 10).EOF)
	data := strings.Repeat("ab界c", 72000) + "tail"
	_, err := io.WriteString(&w, data)
	require.NoError(t, err)
	require.Equal(t, "tail", w.Page(-1, 4).Text)
	first := w.Page(0, 100)
	require.GreaterOrEqual(t, first.Offset, int64(len(data)-InlineLimit))
	require.True(t, utf8.ValidString(first.Text))
	require.Equal(t, data[first.Offset:first.Next], first.Text)
	next := w.Page(first.Next, 999999)
	require.LessOrEqual(t, len(next.Text), MaxPageBytes)
	require.Equal(t, data[first.Next:next.Next], next.Text)
	require.True(t, w.Page(1<<62, 16).EOF)
}

func TestWindowTinyPageReturnsOneWholeRune(t *testing.T) {
	var w Window
	_, err := io.WriteString(&w, "界hello")
	require.NoError(t, err)
	first := w.Page(0, 1)
	require.Equal(t, "界", first.Text)
	require.Equal(t, "h", w.Page(first.Next, 1).Text)
}
