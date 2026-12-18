package update

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func response(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func TestVersions(t *testing.T) {
	for _, version := range []string{"0.9.1", "v0.9.1"} {
		c := New(version, t.TempDir())
		for _, tag := range []string{"v0.10.0", "v0.9.11", "v1.0.0"} {
			require.True(t, c.Newer(tag))
		}
		for _, tag := range []string{"v0.9.1", "v0.8.19", "v0.09.2", "v1.0.0-beta", "1.0.0", "v1.0.0/x", "v2.0.0\n", "v99999999999999999.0.0"} {
			require.False(t, c.Newer(tag))
			require.Error(t, c.Install(t.Context(), Release{Tag: tag}))
		}
	}
	for _, version := range []string{"dev", "v0.9.1-15-gabc", "0.9.1-dirty", ""} {
		c := New(version, t.TempDir())
		require.False(t, c.AutomaticEnabled())
		require.False(t, c.Newer("v1.0.0"))
	}
}

func TestDailyChecksAndManualRefresh(t *testing.T) {
	t.Setenv("PACKETCODE_NO_UPDATE_CHECK", "")
	home := t.TempDir()
	c := New("0.9.1", home)
	var requests atomic.Int32
	c.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, metadataURL, req.URL.String())
		require.Empty(t, req.Header.Get("Authorization"))
		require.Empty(t, req.Header.Get("Cookie"))
		requests.Add(1)
		return response(200, `{"tag_name":"v0.10.0","body":"New\u001b[2J feature\u202e"}`), nil
	})
	r, err := c.Check(t.Context(), true)
	require.NoError(t, err)
	require.Equal(t, "New feature", r.Notes)
	another := New("0.9.1", home)
	another.http = c.http
	cached, err := another.Check(t.Context(), true)
	require.NoError(t, err)
	require.Equal(t, r.Tag, cached.Tag)
	require.Empty(t, cached.Notes)
	require.EqualValues(t, 1, requests.Load())
	second, err := c.Check(t.Context(), false)
	require.NoError(t, err)
	require.Equal(t, r, second)
	require.EqualValues(t, 2, requests.Load())
	file := filepath.Join(home, "update-check.json")
	require.NoError(t, os.WriteFile(file, []byte(`{"at":"2020-01-01T00:00:00Z","tag":"v0.9.0"}`), 0600))
	_, err = c.Check(t.Context(), true)
	require.NoError(t, err)
	require.EqualValues(t, 3, requests.Load())
	t.Setenv("PACKETCODE_NO_UPDATE_CHECK", "1")
	require.False(t, c.AutomaticEnabled())
	skip, err := c.Check(t.Context(), true)
	require.NoError(t, err)
	require.Empty(t, skip.Tag)
	_, err = c.Check(t.Context(), false)
	require.NoError(t, err)
	require.EqualValues(t, 4, requests.Load())
}

func TestSimultaneousChecks(t *testing.T) {
	t.Setenv("PACKETCODE_NO_UPDATE_CHECK", "")
	c := New("0.9.1", t.TempDir())
	started, release := make(chan struct{}), make(chan struct{})
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		close(started)
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-release:
			return response(200, `{"tag_name":"v0.10.0"}`), nil
		}
	})
	done := make(chan error, 1)
	go func() { _, err := c.Check(t.Context(), true); done <- err }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("check did not start")
	}
	r, err := c.Check(t.Context(), true)
	close(release)
	require.NoError(t, <-done)
	require.NoError(t, err)
	require.Empty(t, r.Tag)
}

func TestOfflineBackoffAndCancellation(t *testing.T) {
	t.Setenv("PACKETCODE_NO_UPDATE_CHECK", "")
	c := New("0.9.1", t.TempDir())
	n := 0
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		n++
		return response(http.StatusForbidden, "private response"), nil
	})
	_, err := c.Check(t.Context(), true)
	require.ErrorContains(t, err, "403")
	require.NotContains(t, err.Error(), "private")
	_, err = c.Check(t.Context(), true)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) { return nil, r.Context().Err() })
	_, err = c.Check(ctx, false)
	require.ErrorIs(t, err, context.Canceled)
}

func TestRejectUntrustedMetadata(t *testing.T) {
	c := New("0.9.1", "")
	for _, data := range []string{"{", "{}", `{"tag_name":"v0.10.0","draft":true}`, `{"tag_name":"v1.0.0","prerelease":true}`, `{"tag_name":"../main"}`, strings.Repeat("x", 1<<20+1)} {
		c.http.Transport = transport(func(*http.Request) (*http.Response, error) { return response(200, data), nil })
		_, err := c.Check(t.Context(), false)
		require.Error(t, err)
	}
	for _, raw := range []string{"http://github.com/file", "https://example.invalid/private", "https://user@github.com/file", "https://github.com:443/file"} {
		u, err := url.Parse(raw)
		require.NoError(t, err)
		require.Error(t, checkRedirect(&http.Request{URL: u}, nil))
	}
	c.http.Transport = transport(func(*http.Request) (*http.Response, error) { return nil, errors.New("private URL") })
	_, err := c.Check(t.Context(), false)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "private")
}
