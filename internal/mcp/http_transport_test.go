package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const wireCredential = "wire-test.value-only_1234"

func TestHTTPTransportRejectsUntrustedWireData(t *testing.T) {
	const valid = `{"jsonrpc":"2.0","id":1,"result":{}}`
	const stream = "text/event-stream"
	const plain = "application/json"
	for _, tc := range []struct {
		name string
		kind string
		body string
		want error
	}{
		{"identity required", plain, valid, errRemoteEncoding},
		{"duplicate encoding", plain, valid, errRemoteEncoding},
		{"header limit", plain, valid, errRemoteNetwork},
		{"oversize", plain, valid + strings.Repeat(" ", 2048), errRemoteLimit},
		{"chunked", plain, valid + strings.Repeat(" ", 2048), errRemoteLimit},
		{"SSE data", stream, "data: " + strings.Repeat(" ", 1025) + valid + "\n\n", errRemoteLimit},
		{"SSE comments", stream, ":" + strings.Repeat("x", 1024) + "\n\ndata: " + valid + "\n\n", errRemoteLimit},
		{"SSE cumulative", stream, strings.Repeat(": x\n\n", 430) + "data: " + valid + "\n\n", errRemoteLimit},
		{"SSE partial", stream, "data: " + valid + "\n", errRemoteProtocol},
		{"SSE short body", stream, "data: " + valid + "\n\n", errRemoteProtocol},
		{"SSE truncated", stream, "data: {", errRemoteProtocol},
		{"SSE UTF8", stream, ":\xff\n\ndata: " + valid + "\n\n", errRemoteProtocol},
		{"broken JSON", plain, "{", errRemoteProtocol},
		{"duplicate message", plain, valid + valid, errRemoteProtocol},
		{"wrong ID", plain, `{"jsonrpc":"2.0","id":2,"result":{}}`, errRemoteProtocol},
		{"repeated ID", plain, `{"jsonrpc":"2.0","id":2,"id":1,"result":{}}`, errRemoteProtocol},
		{"string ID", plain, `{"jsonrpc":"2.0","id":"1","result":{}}`, errRemoteProtocol},
		{"batch", plain, "[" + valid + "]", errRemoteProtocol},
		{"wrong type", "text/html", valid, errRemoteProtocol},
		{"bad session", plain, valid, errRemoteProtocol},
		{"duplicate session", plain, valid, errRemoteProtocol},
		{"RPC server error", plain, `{"jsonrpc":"2.0","id":1,"error":{"code":-1,"message":"` + wireCredential + `"}}`, errRemoteRPC},
		{"malformed RPC server error", plain, `{"jsonrpc":"2.0","id":1,"error":{"message":"` + wireCredential + `"}}`, errRemoteProtocol},
		{"duplicate result and error", plain, `{"jsonrpc":"2.0","id":1,"error":{"code":-1,"message":"error"},"result":{}}`, errRemoteProtocol},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.kind)
				switch tc.name {
				case "identity required":
					w.Header().Set("Content-Encoding", "gzip")
				case "duplicate encoding":
					w.Header().Add("Content-Encoding", "identity")
					w.Header().Add("Content-Encoding", "br")
				case "header limit":
					w.Header().Set(sessionHeader, strings.Repeat(wireCredential, 128))
				case "SSE short body":
					w.Header().Set("Content-Length", "2048")
				case "bad session":
					w.Header().Set(sessionHeader, "not visible "+wireCredential)
				case "duplicate session":
					w.Header().Add(sessionHeader, "one")
					w.Header().Add(sessionHeader, wireCredential)
				case "chunked", "SSE cumulative":
					w.(http.Flusher).Flush()
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			defer s.Close()
			cfg := wireContract(s.URL)
			cfg.Limits = RemoteResourceLimits{MaxHeaderBytes: 1024, MaxResponseBytes: 2048, MaxOutputBytes: 1024, MaxEventBytes: 1024}
			tr := testWire(t, cfg)
			raw, err := tr.call(t.Context(), "initialize", nil)
			require.ErrorIs(t, err, tc.want)
			require.NotContains(t, err.Error(), wireCredential)
			require.Empty(t, raw)
			require.Empty(t, tr.sessionID())
		})
	}
}

func TestHTTPTransportBoundsInterleavedRequests(t *testing.T) {
	var replies atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rpc map[string]json.RawMessage
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&rpc))
		if rpc["method"] == nil {
			replies.Add(1)
			assert.JSONEq(t, `{"code":-32601,"message":"method not supported"}`, string(rpc["error"]))
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i := range maxRemoteServerRequests + 1 {
			fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%d,\"method\":\"unknown\"}\n\n", i)
		}
		fmt.Fprint(w, "data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n\n")
	}))
	defer s.Close()
	tr := testWire(t, wireContract(s.URL))
	_, err := tr.call(t.Context(), "tools/list", nil)
	require.ErrorIs(t, err, errRemoteLimit)
	require.EqualValues(t, maxRemoteServerRequests, replies.Load())
}

func TestHTTPTransportConcurrentClose(t *testing.T) {
	var deletes atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deletes.Add(1)
			assert.Equal(t, "opaque", r.Header.Get(sessionHeader))
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get(sessionHeader) == "" {
			w.Header().Set(sessionHeader, "opaque")
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
			return
		}
		close(started)
		<-release
	}))
	defer s.Close()
	defer close(release)
	tr := testWire(t, wireContract(s.URL))
	_, err := tr.call(t.Context(), "initialize", nil)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := tr.call(t.Context(), "tools/call", nil)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("tool call did not start")
	}
	closed := make(chan error, 2)
	for range 2 {
		go func() { closed <- tr.close(t.Context()) }()
	}
	for range 2 {
		require.NoError(t, <-closed)
	}
	require.ErrorIs(t, <-done, context.Canceled)
	require.EqualValues(t, 1, deletes.Load())
}

func TestHTTPTransportAbortsNeverReconnect(t *testing.T) {
	for _, mode := range []string{"timeout", "parent", "abort", "disconnect", "expired", "session change", "bad notification"} {
		t.Run(mode, func(t *testing.T) {
			var requests atomic.Int32
			started := make(chan struct{})
			release := make(chan struct{})
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := requests.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if n == 1 {
					w.Header().Set(sessionHeader, "fixture")
					fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
					return
				}
				if n != 2 {
					t.Error("unexpected retry or DELETE")
					w.WriteHeader(500)
					return
				}
				close(started)
				switch mode {
				case "expired":
					http.Error(w, wireCredential, http.StatusNotFound)
				case "session change":
					w.Header().Set(sessionHeader, "other")
					fmt.Fprint(w, `{"jsonrpc":"2.0","id":2,"result":{}}`)
				case "bad notification":
					w.WriteHeader(http.StatusAccepted)
					fmt.Fprint(w, wireCredential)
				case "disconnect":
					w.Header().Set("Content-Length", "2048")
					fmt.Fprint(w, `{"jsonrpc":"2.0","id":2,"result":{}}`)
				default:
					w.(http.Flusher).Flush()
					<-release
				}
			}))
			defer s.Close()
			defer close(release)
			cfg := wireContract(s.URL)
			cfg.Timeout = time.Second
			tr := testWire(t, cfg)
			_, err := tr.call(t.Context(), "initialize", nil)
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				if mode == "bad notification" {
					done <- tr.notify(ctx, "notifications/initialized", nil)
					return
				}
				_, err := tr.call(ctx, "tools/call", nil)
				done <- err
			}()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("request did not start")
			}
			want := errRemoteProtocol
			switch mode {
			case "timeout":
				want = context.DeadlineExceeded
			case "abort":
				tr.abort()
				want = context.Canceled
			case "parent":
				cancel()
				want = context.Canceled
			case "expired":
				want = ErrServerExited
			}
			select {
			case result := <-done:
				require.ErrorIs(t, result, want)
				require.NotContains(t, result.Error(), wireCredential)
			case <-time.After(3 * time.Second):
				t.Fatal("HTTP operation did not return")
			}
			tr.abort()
			require.NoError(t, tr.close(t.Context()))
			require.EqualValues(t, 2, requests.Load())
		})
	}
}

func wireContract(origin string) RemoteHTTPTrustContract {
	c := validPublicRemoteContract()
	c.Endpoint = origin + "/mcp"
	c.AllowedOrigins = []string{origin}
	c.AllowedAddressClasses = []AddressClass{AddressLoopback}
	if strings.HasPrefix(origin, "http://") {
		c.TLSMode = TLSNone
		c.AllowPlainHTTP = true
	}
	c.Timeout = 5 * time.Second
	return c
}

func testWire(t *testing.T, c RemoteHTTPTrustContract) *httpTransport {
	t.Helper()
	trust, err := ValidateRemoteHTTPTrust(c)
	require.NoError(t, err)
	transport, err := newHTTPTransport(trust, wireCredential)
	require.NoError(t, err)
	t.Cleanup(transport.abort)
	return transport
}

func TestHTTPTransportSessionAndStreaming(t *testing.T) {
	var requests atomic.Int32
	release := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/mcp", r.URL.RequestURI())
		assert.Equal(t, "identity", r.Header.Get("Accept-Encoding"))
		assert.Equal(t, "Bearer "+wireCredential, r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("Cookie"))
		w.Header().Add("Set-Cookie", "ignored=not-a-bearer")
		n := requests.Add(1)
		if n == 1 {
			assert.Empty(t, r.Header.Get(sessionHeader))
			assert.Empty(t, r.Header.Get(versionHeader))
		} else {
			assert.Equal(t, "opaque-id", r.Header.Get(sessionHeader))
			assert.Equal(t, ProtocolVersion, r.Header.Get(versionHeader))
		}
		if n == 5 {
			assert.Equal(t, http.MethodDelete, r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "application/json, text/event-stream", r.Header.Get("Accept"))
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		var rpc map[string]json.RawMessage
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&rpc))
		assert.Equal(t, `"2.0"`, string(rpc["jsonrpc"]))
		switch n {
		case 1:
			assert.Equal(t, `"initialize"`, string(rpc["method"]))
			assert.Equal(t, "1", string(rpc["id"]))
			w.Header().Set(sessionHeader, "opaque-id")
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			fmt.Fprint(w, `{"id":1,"jsonrpc":"2.0","result":{"ready":true}}`)
		case 2:
			assert.Equal(t, `"notifications/initialized"`, string(rpc["method"]))
			assert.NotContains(t, rpc, "id")
			w.WriteHeader(http.StatusAccepted)
		case 3:
			assert.Equal(t, `"tools/call"`, string(rpc["method"]))
			assert.Equal(t, "2", string(rpc["id"]))
			w.Header().Set("Content-Type", "text/event-stream; charset=UTF-8")
			fmt.Fprint(w, "\xef\xbb\xbf: keepalive\r\n\r\n")
			fmt.Fprint(w, `data: {"jsonrpc":"2.0","method":"notifications/progress","params":{}}`+"\r\r")
			fmt.Fprint(w, `data: {"jsonrpc":"2.0","method":"ping","id":"probe"}`+"\r\n\r\n")
			fmt.Fprint(w, "event: message\nid: discarded\nretry: 10\n")
			fmt.Fprint(w, `data: {"id":2,`+"\r\n"+`data:"jsonrpc":"2.0","result":{"ok":true}}`+"\r\n\r\n")
			w.(http.Flusher).Flush()
			<-release // receipt must not wait for EOF
		case 4:
			assert.Equal(t, `"probe"`, string(rpc["id"]))
			assert.Equal(t, "{}", string(rpc["result"]))
			w.WriteHeader(http.StatusAccepted)
		default:
			t.Error("unexpected repeat request")
		}
	}))
	defer s.Close()
	defer close(release)
	tr := testWire(t, wireContract(s.URL))
	ctx := t.Context()
	raw, err := tr.call(ctx, "initialize", nil)
	require.NoError(t, err)
	require.JSONEq(t, `{"ready":true}`, string(raw))
	require.NoError(t, tr.notify(ctx, "notifications/initialized", nil))
	raw, err = tr.call(ctx, "tools/call", nil)
	require.NoError(t, err)
	require.JSONEq(t, `{"ok":true}`, string(raw))
	require.NoError(t, tr.close(ctx))
	require.NoError(t, tr.close(ctx))
	_, err = tr.call(ctx, "tools/list", nil)
	require.ErrorIs(t, err, ErrServerExited)
	require.EqualValues(t, 5, requests.Load())
}

func TestHTTPTransportTrustPrecedesNetwork(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer s.Close()
	cfg := wireContract(s.URL)
	trust, err := ValidateRemoteHTTPTrust(cfg)
	require.NoError(t, err)
	for _, key := range []string{"", "short", wireCredential + "\nspoofed"} {
		tr, err := newHTTPTransport(trust, key)
		require.Error(t, err)
		require.Nil(t, tr)
		require.NotContains(t, err.Error(), wireCredential)
	}
	cfg.MaxRedirectHops = 7
	untrusted, err := ValidateRemoteHTTPTrust(cfg)
	require.Error(t, err)
	tr, err := newHTTPTransport(untrusted, wireCredential)
	require.Error(t, err)
	require.Nil(t, tr)
	require.Zero(t, calls.Load())
}

func TestHTTPTransportPinnedDNSAndProxy(t *testing.T) {
	var proxyCalls, requests, lookups atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyCalls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer proxy.Close()
	for _, name := range []string{"ALL_PROXY", "HTTPS_PROXY", "HTTP_PROXY"} {
		t.Setenv(name, proxy.URL)
	}
	t.Setenv("NO_PROXY", "")
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		assert.True(t, strings.HasPrefix(r.Host, "wire.invalid:"))
		assert.Equal(t, "Bearer "+wireCredential, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	defer s.Close()
	cfg := wireContract(strings.Replace(s.URL, "127.0.0.1", "wire.invalid", 1))
	tr := testWire(t, cfg)
	tr.resolve = func(_ context.Context, network, host string) ([]netip.Addr, error) {
		assert.Equal(t, "ip", network)
		assert.Equal(t, "wire.invalid", host)
		switch lookups.Add(1) {
		case 1:
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		case 2:
			return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("192.0.2.4")}, nil
		case 3:
			return nil, nil
		default:
			return nil, errors.New(wireCredential)
		}
	}
	_, err := tr.call(t.Context(), "initialize", nil)
	require.NoError(t, err)
	for range 3 {
		_, err = tr.call(t.Context(), "tools/list", nil)
		require.ErrorIs(t, err, errRemoteAddress)
		require.NotContains(t, err.Error(), wireCredential)
	}
	require.EqualValues(t, 4, lookups.Load())
	require.EqualValues(t, 1, requests.Load())
	require.Zero(t, proxyCalls.Load())
}

func TestHTTPTransportRejectsUntrustedTLS(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer s.Close()
	tr := testWire(t, wireContract(s.URL))
	_, err := tr.call(t.Context(), "initialize", nil)
	require.ErrorIs(t, err, errRemoteNetwork)
	require.Zero(t, calls.Load())
}

func TestHTTPTransportCancelDuringTLSHandshake(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	tr := testWire(t, wireContract("https://"+ln.Addr().String()))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := tr.call(ctx, "initialize", nil)
		done <- err
	}()
	require.NoError(t, ln.(*net.TCPListener).SetDeadline(time.Now().Add(5*time.Second)))
	conn, err := ln.Accept()
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
	var b [1]byte
	_, err = io.ReadFull(conn, b[:])
	require.NoError(t, err)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	_, err = io.Copy(io.Discard, conn)
	if e, ok := err.(net.Error); ok {
		require.False(t, e.Timeout(), "caller cancellation left a TLS connection alive")
	}
}

func TestHTTPTransportNeverReplaysPOST(t *testing.T) {
	var leaked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		leaked.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer other.Close()
	for _, status := range []int{301, 302, 303, 307, 308} {
		for _, target := range []string{"/same", other.URL, "/same?access_token=" + wireCredential} {
			var attempts atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if attempts.Add(1) > 1 {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				assert.Equal(t, "POST", r.Method)
				assert.NotZero(t, r.ContentLength)
				w.Header().Set("Location", target)
				w.WriteHeader(status)
			}))
			cfg := wireContract(s.URL)
			cfg.RedirectMode, cfg.MaxRedirectHops = RedirectSameOrigin, 2
			tr := testWire(t, cfg)
			_, err := tr.call(t.Context(), "tools/call", map[string]string{"name": "write"})
			s.Close()
			require.ErrorIs(t, err, errRemoteRedirect)
			require.NotContains(t, err.Error(), wireCredential)
			require.EqualValues(t, 1, attempts.Load())
		}
	}
	require.Zero(t, leaked.Load())
}

func TestHTTPTransportRefusesQueryAndFragmentRedirects(t *testing.T) {
	for _, location := range []string{"/next?", "/next#", "/next?q=1", "/next#part"} {
		var requests atomic.Int32
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusTemporaryRedirect)
		}))
		cfg := wireContract(s.URL)
		cfg.RedirectMode, cfg.MaxRedirectHops = RedirectSameOrigin, 2
		tr := testWire(t, cfg)
		_, err := tr.roundTrip(t.Context(), http.MethodGet, nil, "", false)
		s.Close()
		require.ErrorIs(t, err, errRemoteRedirect)
		require.EqualValues(t, 1, requests.Load(), location)
	}
}

func TestHTTPTransportRechecksBodylessRedirects(t *testing.T) {
	var requests atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		assert.Equal(t, "GET", r.Method)
		assert.Zero(t, r.ContentLength)
		assert.Equal(t, "Bearer "+wireCredential, r.Header.Get("Authorization"))
		http.Redirect(w, r, "/second", http.StatusTemporaryRedirect)
	}))
	defer s.Close()
	cfg := wireContract(strings.Replace(s.URL, "127.0.0.1", "wire.invalid", 1))
	for _, tc := range []struct {
		mode         RedirectMode
		hops         int
		rebind       bool
		wantRequests int32
		want         error
	}{
		{RedirectDeny, 0, false, 1, errRemoteRedirect},
		{RedirectSameOrigin, 2, false, 3, errRemoteRedirect},
		{RedirectSameOrigin, 2, true, 1, errRemoteAddress},
	} {
		cfg.RedirectMode, cfg.MaxRedirectHops = tc.mode, tc.hops
		tr := testWire(t, cfg)
		var lookups atomic.Int32
		tr.resolve = func(context.Context, string, string) ([]netip.Addr, error) {
			if lookups.Add(1) == 2 && tc.rebind {
				return []netip.Addr{netip.MustParseAddr("192.0.2.1")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		requests.Store(0)
		_, err := tr.roundTrip(t.Context(), http.MethodGet, nil, "", false)
		require.ErrorIs(t, err, tc.want)
		require.Equal(t, tc.wantRequests, requests.Load())
	}
}
