package mcp

import (
	"context"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Linux's system root loader accepts SSL_CERT_FILE and caches the result.
// Isolate that cache in a child so no other test can trust this fixture.
func TestHTTPTransportSystemTLS(t *testing.T) {
	const portKey = "PACKETCODE_TEST_MCP_TLS_PORT"
	if port := os.Getenv(portKey); port != "" {
		_, err := strconv.ParseUint(port, 10, 16)
		require.NoError(t, err)
		for _, host := range []string{"example.com", "mismatch.invalid"} {
			tr := testWire(t, wireContract("https://"+host+":"+port))
			tr.resolve = func(_ context.Context, _, name string) ([]netip.Addr, error) {
				assert.Equal(t, host, name)
				return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
			}
			_, err := tr.call(t.Context(), "initialize", nil)
			if host == "example.com" {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, errRemoteNetwork)
			}
		}
		return
	}

	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		assert.Equal(t, "example.com", r.TLS.ServerName)
		assert.Equal(t, "Bearer "+wireCredential, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	require.NoError(t, err)
	dir := t.TempDir()
	cert := filepath.Join(dir, "fixture.pem")
	require.NoError(t, os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	exe, err := os.Executable()
	require.NoError(t, err)
	child := exec.CommandContext(ctx, exe, "-test.run=^TestHTTPTransportSystemTLS$")
	child.Env = []string{portKey + "=" + port, "SSL_CERT_FILE=" + cert, "SSL_CERT_DIR=" + dir}
	out, err := child.CombinedOutput()
	require.NoError(t, err, string(out))
	require.EqualValues(t, 1, requests.Load())
}
