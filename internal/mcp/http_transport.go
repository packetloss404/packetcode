package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

const (
	sessionHeader = "Mcp-Session-Id"
	versionHeader = "MCP-Protocol-Version"
)

// Never return a URL error, response body, HTTP status text, session ID or
// server-supplied error. Even malformed headers can contain credentials.
var (
	errRemoteRPC      = errors.New("remote MCP request rejected by server")
	errRemoteProtocol = errors.New("invalid remote MCP response")
	errRemoteNetwork  = errors.New("remote MCP connection failed or response headers exceeded limit")
	errRemoteAddress  = errors.New("remote MCP address resolution or trust check failed")
	errRemoteRedirect = errors.New("remote MCP redirect refused")
	errRemoteLimit    = errors.New("remote MCP response exceeds configured limit")
	errRemoteEncoding = errors.New("remote MCP response encoding refused")
)

// One logical MCP session. Each wire operation uses a fresh validated
// connection, without transparent HTTP retries, cookies or proxy discovery.
// https://modelcontextprotocol.io/specification/2025-06-18/basic/transports
type httpTransport struct {
	bound      *BoundRemoteHTTPTrust
	credential string
	resolve    func(context.Context, string, string) ([]netip.Addr, error)
	nextID     atomic.Int64
	lifetime   context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	session    string
}

func newHTTPTransport(trust *ValidatedRemoteHTTPTrust, credential string) (*httpTransport, error) {
	bound, err := trust.BindRuntime(credential)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &httpTransport{
		bound: bound, credential: credential,
		resolve:  (&net.Resolver{StrictErrors: true}).LookupNetIP,
		lifetime: ctx, cancel: cancel,
	}, nil
}

func (t *httpTransport) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return t.post(ctx, t.nextID.Add(1), method, params)
}

func (t *httpTransport) notify(ctx context.Context, method string, params any) error {
	_, err := t.post(ctx, 0, method, params)
	return err
}

func (t *httpTransport) post(parent context.Context, id int64, method string, params any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(parent, t.bound.validated.Timeout())
	defer cancel()
	stop := context.AfterFunc(t.lifetime, cancel)
	defer stop()
	session := t.sessionID()
	if t.lifetime.Err() != nil {
		return nil, ErrServerExited
	}
	body, err := json.Marshal(struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int64  `json:"id,omitempty"`
		Method  string `json:"method"`
		Params  any    `json:"params,omitempty"`
	}{JSONRPCVersion, id, method, params})
	if err != nil {
		return nil, errors.New("invalid remote MCP request")
	}
	initial := method == "initialize"
	resp, err := t.roundTrip(ctx, http.MethodPost, body, session, initial)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound && session != "" {
		return nil, ErrServerExited // Reinitialize only on an explicit restart.
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, errors.New("remote MCP authorization failed")
	}
	next, err := responseSession(resp.Header, session, initial)
	if err != nil {
		return nil, err
	}
	if id == 0 {
		return nil, checkAccepted(ctx, resp)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("remote MCP request failed")
	}
	result, err := t.readResponse(ctx, resp, id, next)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	if initial && next != "" {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.lifetime.Err() != nil {
			return nil, ErrServerExited
		}
		t.session = next
	}
	return result, nil
}

func responseSession(h http.Header, current string, initial bool) (string, error) {
	values := h.Values(sessionHeader)
	if len(values) == 0 {
		return current, nil
	}
	if len(values) != 1 || values[0] == "" || (!initial && values[0] != current) {
		return "", errRemoteProtocol
	}
	for _, r := range values[0] {
		if r < 0x21 || r > 0x7e {
			return "", errRemoteProtocol
		}
	}
	return values[0], nil
}

func checkAccepted(ctx context.Context, resp *http.Response) error {
	if resp.StatusCode != http.StatusAccepted || resp.ContentLength > 0 {
		return errRemoteProtocol
	}
	var one [1]byte
	n, err := resp.Body.Read(one[:])
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if n != 0 || err != io.EOF || len(resp.Trailer) != 0 {
		return errRemoteProtocol
	}
	return nil
}

func (t *httpTransport) abort() {
	t.cancel()
}

func (t *httpTransport) sessionID() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.session
}

func (t *httpTransport) close(parent context.Context) error {
	t.mu.Lock()
	if t.lifetime.Err() != nil {
		t.mu.Unlock()
		return nil
	}
	t.cancel()
	session := t.session
	t.mu.Unlock()
	if session == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, t.bound.validated.Timeout())
	defer cancel()
	resp, err := t.roundTrip(ctx, http.MethodDelete, nil, session, false)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusAccepted, http.StatusNoContent, http.StatusMethodNotAllowed, http.StatusNotFound:
		return nil
	}
	return errors.New("remote MCP session termination failed")
}

// Dial only numeric endpoints from the fully vetted answer. The request URL
// retains the original hostname for Host, SNI and system-root verification.
func (t *httpTransport) dial(ctx context.Context, addr string) (net.Conn, error) {
	trust := t.bound.validated
	target := trust.Endpoint()
	if addr != target.Host {
		return nil, errRemoteAddress
	}
	host := target.Hostname()
	ip, err := netip.ParseAddr(host)
	addrs := []netip.Addr{ip}
	if err != nil {
		addrs, err = t.resolve(ctx, "ip", host)
		if err != nil {
			return nil, errRemoteAddress
		}
	}
	if !trust.ResolvedAddressesAllowed(addrs) {
		return nil, errRemoteAddress
	}
	var dialer net.Dialer
	for _, candidate := range addrs {
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(candidate.String(), target.Port()))
		if err == nil {
			// net/http can detach the TLS handshake from the request
			// context. No connection is reused, so close it on either
			// cancellation or the request deadline, even during TLS.
			context.AfterFunc(ctx, func() { _ = conn.Close() })
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, errRemoteNetwork
}

func (t *httpTransport) roundTrip(ctx context.Context, method string, body []byte, session string, initial bool) (*http.Response, error) {
	trust := t.bound.validated
	u := trust.Endpoint()
	limits := trust.ResourceLimits()
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	// RoundTrip has no automatic redirects. HTTP/1 on a new connection
	// removes the replay paths used by HTTP/2 and pooled stale connections.
	tr := &http.Transport{
		Protocols: protocols, DisableKeepAlives: true, DisableCompression: true,
		MaxResponseHeaderBytes: int64(limits.MaxHeaderBytes),
		ReadBufferSize:         min(4096, limits.MaxHeaderBytes),
		DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
			// The standard transport can detach a dial from the request's
			// deadline to keep a pooled connection. Always use our own context.
			return t.dial(ctx, addr)
		},
	}
	for hop := 1; ; hop++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !trust.OriginAllowed(u.String()) {
			return nil, errRemoteAddress
		}
		req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
		if err != nil {
			return nil, errRemoteProtocol
		}
		req.GetBody = nil
		req.Header.Set("Accept-Encoding", "identity")
		req.Header.Set("Accept", "text/event-stream")
		if method == http.MethodPost {
			req.Header.Set("Accept", "application/json, text/event-stream")
			req.Header.Set("Content-Type", "application/json")
		}
		if !initial {
			req.Header.Set(versionHeader, ProtocolVersion)
		}
		if session != "" {
			req.Header.Set(sessionHeader, session)
		}
		if t.credential != "" {
			if !t.bound.CredentialsAllowed(req.URL.String()) {
				return nil, errRemoteAddress
			}
			req.Header.Set("Authorization", "Bearer "+t.credential)
		}
		resp, err := tr.RoundTrip(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if errors.Is(err, errRemoteAddress) {
				return nil, errRemoteAddress
			}
			return nil, errRemoteNetwork
		}
		enc := resp.Header.Values("Content-Encoding")
		if len(enc) > 1 || len(enc) == 1 && !strings.EqualFold(enc[0], "identity") {
			_ = resp.Body.Close()
			return nil, errRemoteEncoding
		}
		if resp.ContentLength > limits.MaxResponseBytes || len(resp.Trailer) != 0 {
			_ = resp.Body.Close()
			return nil, errRemoteLimit
		}
		if resp.StatusCode/100 != 3 {
			return resp, nil
		}
		_ = resp.Body.Close()
		locations := resp.Header.Values("Location")
		// Resolve only after checking the raw value. URL parsing can drop
		// an empty fragment marker before endpoint validation sees it.
		if len(locations) != 1 || locations[0] == "" || strings.ContainsAny(locations[0], "?#") {
			return nil, errRemoteRedirect
		}
		next, err := u.Parse(locations[0])
		if err != nil {
			return nil, errRemoteRedirect
		}
		attempt := RemoteRedirectAttempt{
			FromURL: u.String(), ToURL: next.String(), StatusCode: resp.StatusCode, Hop: hop,
			PreviousMethod: method, NextMethod: method, PreviousHasBody: len(body) != 0, NextHasBody: len(body) != 0,
		}
		if trust.RedirectAllowed(attempt) != nil {
			return nil, errRemoteRedirect
		}
		u, _, _, err = parseEndpoint(next.String())
		if err != nil {
			return nil, errRemoteRedirect
		}
	}
}

func (t *httpTransport) readResponse(ctx context.Context, resp *http.Response, id int64, session string) (json.RawMessage, error) {
	if len(resp.Header.Values("Content-Type")) != 1 {
		return nil, errRemoteProtocol
	}
	kind, params, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8") {
		return nil, errRemoteProtocol
	}
	limits := t.bound.validated.ResourceLimits()
	body := &io.LimitedReader{R: resp.Body, N: limits.MaxResponseBytes + 1}
	switch kind {
	case "application/json":
		payload, err := io.ReadAll(body)
		if body.N == 0 {
			return nil, errRemoteLimit
		}
		if err != nil || len(resp.Trailer) != 0 || !utf8.Valid(payload) {
			return nil, errRemoteProtocol
		}
		return decodeWireResponse(payload, id, nil)
	case "text/event-stream":
		result, err := t.readEvents(ctx, body, id, session)
		// Streams can stay open after a complete event. A fixed-length
		// response, however, must deliver all the bytes it promised.
		if err == nil && resp.ContentLength >= 0 {
			if _, readErr := io.Copy(io.Discard, body); readErr != nil || limits.MaxResponseBytes+1-body.N != resp.ContentLength {
				return nil, errRemoteProtocol
			}
		}
		return result, err
	}
	return nil, errRemoteProtocol
}
