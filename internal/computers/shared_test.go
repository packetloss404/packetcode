package computers

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func loadWindows(t *testing.T, dir string, n int) []*Registry {
	t.Helper()
	windows := make([]*Registry, n)
	for i := range windows {
		r, err := Load(dir)
		require.NoError(t, err)
		windows[i] = r
	}
	return windows
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	r, err := Load(dir)
	require.NoError(t, err)
	var out []string
	for _, c := range r.List() {
		out = append(out, c.Name)
	}
	return out
}

func TestSecondWindowKeepsTheFirstWindowsComputers(t *testing.T) {
	dir := t.TempDir()
	windows := loadWindows(t, dir, 1)
	_, err := windows[0].Upsert(Computer{Name: "old", Kind: KindLocal})
	require.NoError(t, err)

	windows = loadWindows(t, dir, 2)
	_, err = windows[0].Upsert(Computer{Name: "build", Kind: KindLocal})
	require.NoError(t, err)
	removed, err := windows[0].Remove("old")
	require.NoError(t, err)
	require.True(t, removed)

	_, err = windows[1].Upsert(Computer{Name: "laptop", Kind: KindLocal})
	require.NoError(t, err)
	assert.Equal(t, []string{"build", "laptop"}, names(t, dir))

	removed, err = windows[1].Remove("old")
	require.NoError(t, err)
	assert.False(t, removed, "another window already removed it")
	removed, err = windows[1].Remove("build")
	require.NoError(t, err)
	assert.True(t, removed, "a computer another window registered can be removed")
	assert.Equal(t, []string{"laptop"}, names(t, dir))
}

func TestSimultaneousWindowsKeepEveryComputer(t *testing.T) {
	dir := t.TempDir()
	windows := loadWindows(t, dir, 12)
	errs := make([]error, len(windows))
	var wg sync.WaitGroup
	for i, r := range windows {
		wg.Go(func() { _, errs[i] = r.Upsert(Computer{Name: fmt.Sprintf("box-%d", i), Kind: KindLocal}) })
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	assert.Len(t, names(t, dir), len(windows))
}

// A newer build may add a row, or replace the file, while this one is open.
func TestSaveKeepsWhatANewerBuildWrote(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	r := loadWindows(t, dir, 1)[0]
	require.NoError(t, os.WriteFile(path, []byte(`{"version":1,"computers":[{"id":"pc_future","name":"future","kind":"hologram"}]}`), 0o600))
	_, err := r.Upsert(Computer{Name: "laptop", Kind: KindLocal})
	require.NoError(t, err)
	assert.Equal(t, 1, r.Unreadable())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"pc_future"`)

	newer := `{"version":99,"computers":[]}`
	require.NoError(t, os.WriteFile(path, []byte(newer), 0o600))
	_, err = r.Upsert(Computer{Name: "second", Kind: KindLocal})
	require.ErrorContains(t, err, "newer than this build supports")
	_, err = r.Remove("laptop")
	require.Error(t, err)
	data, err = os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, newer, string(data))
}
