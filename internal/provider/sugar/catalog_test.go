package sugar

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSugarWarmupRequiresTrustedEndpointAndRespectsCancellation(t *testing.T) {
	t.Setenv("SUGAR_TASK_API_ROOT", "")
	for _, base := range []string{"http://sugar.example", "https://user@sugar.example", "https://sugar.example/path?key=echo", "https://sugar.example/#token", "file:///local"} {
		p := NewWithBaseURL(base, "fixture-key")
		p.PrepareModel(t.Context(), "sugar/glm")
		require.Zero(t, p.catalogRequest)
		require.Error(t, ValidateBaseURL(p.client.BaseURL))
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		<-r.Context().Done()
	}))
	defer srv.Close()
	p := NewWithBaseURL(srv.URL, "fixture-key")
	p.PrepareModel(t.Context(), "other/model")
	require.Zero(t, calls.Load())
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	p.PrepareModel(ctx, "sugar/glm")
	require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
	require.Equal(t, 200000, p.ContextWindow("sugar/glm"))
}

func TestSugarCatalogRuntimeMetadataIsPerMemberAndReplaced(t *testing.T) {
	t.Setenv("SUGAR_TASK_API_ROOT", "")
	const id = "sugar/subq/subq-savant-1.4"
	var empty atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case empty.Load():
			fmt.Fprint(w, `{"data":[]}`)
		case r.Header.Get("Authorization") == "Bearer candidate-key":
			fmt.Fprint(w, `{"data":[{"id":"sugar/glm","context_window":81000}]}`)
		default:
			fmt.Fprint(w, `{"data":[
				{"id":"sugar/glm","name":"GLM 5.4","context_window":524288,"capabilities":{"tools":false,"reasoning":true},"sugar":{"featured":true,"rank":2,"kind":"stable","billing":"allowance_first","supports_zdr":true,"max_output_tokens":8192}},
				{"id":"sugar/subq/subq-savant-1.4","name":"Savant","status":"preview","context_window":4000000,"capabilities":{"tools":true,"json":true},"sugar":{"rank":3,"kind":"direct","use_case":"Long context","model_type":"chat","billing":"metered"}},
				{"id":"sugar/example/embed","sugar":{"model_type":"embedding"}},
				{"id":"sugar/example/local","sugar":{"model_type":"chat","billing":"local"}},
				{"id":"sugar/example/rank","sugar":{"model_type":"rerank"}}
			]}`)
		}
	}))
	defer server.Close()
	p := NewWithBaseURL(server.URL, "active-key")
	require.Equal(t, 4_000_000, p.ContextWindow(id))
	ms, err := p.ListModels(context.Background())
	require.NoError(t, err)
	require.Len(t, ms, 3)
	require.Equal(t, "local", ms[2].Catalog.Billing)
	require.Equal(t, "GLM 5.4", ms[0].DisplayName)
	require.True(t, ms[0].Catalog.Featured)
	require.Equal(t, 2, ms[0].Catalog.Rank)
	require.True(t, ms[0].Catalog.SupportsZDR)
	require.Equal(t, 8192, ms[0].Catalog.MaxOutputTokens)
	require.True(t, ms[0].Catalog.Reasoning)
	require.False(t, p.SupportsTools("sugar/glm"))
	require.True(t, ms[1].Catalog.Preview)
	require.Equal(t, "metered", ms[1].Catalog.Billing)
	require.Equal(t, "Long context", ms[1].Catalog.UseCase)
	require.Equal(t, 4_000_000, p.ContextWindow(id))
	require.True(t, p.SupportsTools(id))
	in, out := p.Pricing(id)
	require.Zero(t, in)
	require.Zero(t, out)
	ms[0].ContextWindow = 10
	require.NoError(t, p.ValidateKey(context.Background(), "candidate-key"))
	require.Equal(t, 524288, p.ContextWindow("sugar/glm"))
	other := NewWithBaseURL(server.URL, "candidate-key")
	_, err = other.ListModels(context.Background())
	require.NoError(t, err)
	require.Equal(t, 81000, other.ContextWindow("sugar/glm"))
	require.Equal(t, 524288, p.ContextWindow("sugar/glm"))
	empty.Store(true)
	ms, err = p.ListModels(context.Background())
	require.NoError(t, err)
	require.Empty(t, ms)
	require.Equal(t, 200000, p.ContextWindow("sugar/glm"))
}

func TestSugarCatalogRejectsUnsafeResponses(t *testing.T) {
	t.Setenv("SUGAR_TASK_API_ROOT", "")
	for _, body := range []string{`{"data":[{"id":"sugar/echo/sgr_testkey"}]}`, `{"data":[{"id":"sugar/evil\ntext"}]}`, `{"data":[{"id":"sugar/glm"},{"id":"sugar/glm"}]}`, `{"data":null}`, `{"data":[]}{}`, "redirect", "error"} {
		t.Run(body, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/models" {
					t.Error("followed redirect")
					return
				}
				switch body {
				case "redirect":
					http.Redirect(w, r, "/echo", http.StatusFound)
				case "error":
					http.Error(w, r.Header.Get("Authorization"), http.StatusUnauthorized)
				default:
					fmt.Fprint(w, body)
				}
			}))
			defer srv.Close()
			_, err := NewWithBaseURL(srv.URL, "sgr_testkey").ListModels(context.Background())
			require.Error(t, err)
			require.NotContains(t, err.Error(), "sgr_testkey")
		})
	}
}

func TestSugarCatalogStaleRefreshCannotReplaceNewerWindow(t *testing.T) {
	t.Setenv("SUGAR_TASK_API_ROOT", "")
	started, release := make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		size := 65536
		if first.CompareAndSwap(false, true) {
			close(started)
			<-release
			size = 16384
		}
		fmt.Fprintf(w, `{"data":[{"id":"sugar/new","name":"\u001b[31munsafe","context_window":%d,"sugar":{"use_case":"sgr_testkey"}}]}`, size)
	}))
	defer srv.Close()
	p := NewWithBaseURL(srv.URL, "sgr_testkey")
	done := make(chan error, 1)
	go func() { _, err := p.ListModels(context.Background()); done <- err }()
	<-started
	ms, err := p.ListModels(context.Background())
	close(release)
	require.NoError(t, err)
	require.NoError(t, <-done)
	require.Equal(t, "sugar/new", ms[0].DisplayName)
	require.Empty(t, ms[0].Catalog.UseCase)
	require.Equal(t, 65536, p.ContextWindow("sugar/new"))
}
