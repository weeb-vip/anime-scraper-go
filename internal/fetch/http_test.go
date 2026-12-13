package fetch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHTTPFetcher(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			assert.Equal(t, "test-agent", r.Header.Get("User-Agent"))
			_, _ = w.Write([]byte(`<html><body><h1 class="title">Bebop</h1></body></html>`))
		case "/gone":
			w.WriteHeader(http.StatusNotFound)
		case "/busy":
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
		case "/blocked":
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write([]byte(`<html><body>Access denied</body></html>`))
		case "/slow":
			time.Sleep(300 * time.Millisecond)
		}
	}))
	defer srv.Close()
	f := NewHTTPFetcher("test-agent")
	ctx := context.Background()

	page, err := f.Fetch(ctx, srv.URL+"/ok", Options{})
	require.NoError(t, err)
	assert.Equal(t, "Bebop", page.Doc.Find("h1.title").Text())
	assert.Equal(t, 200, page.Status)
	assert.False(t, page.Partial)

	_, err = f.Fetch(ctx, srv.URL+"/gone", Options{})
	assert.ErrorIs(t, err, ErrNotFound)

	_, err = f.Fetch(ctx, srv.URL+"/busy", Options{})
	var status *StatusError
	require.ErrorAs(t, err, &status)
	assert.Equal(t, 429, status.Status)
	assert.Equal(t, 7*time.Second, status.RetryAfter)

	_, err = f.Fetch(ctx, srv.URL+"/blocked", Options{})
	require.ErrorAs(t, err, &status, "a block page is an error, not an empty page")
	assert.Equal(t, 405, status.Status)

	_, err = f.Fetch(ctx, srv.URL+"/slow", Options{LoadTimeout: 20 * time.Millisecond})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out")
}

type countingFetcher struct{ n int32 }

func (c *countingFetcher) Fetch(context.Context, string, Options) (*Page, error) {
	atomic.AddInt32(&c.n, 1)
	return &Page{}, nil
}
func (c *countingFetcher) Close() error { return errors.New("closed") }

func TestRateLimitedSpacesLoadsPerHost(t *testing.T) {
	inner := &countingFetcher{}
	f := NewRateLimited(inner, 20) // one every 50ms
	start := time.Now()
	for i := 0; i < 3; i++ {
		_, err := f.Fetch(context.Background(), "https://myanimelist.net/anime/1", Options{})
		require.NoError(t, err)
	}
	assert.GreaterOrEqual(t, time.Since(start), 90*time.Millisecond)
	assert.EqualValues(t, 3, inner.n)
	assert.EqualError(t, f.Close(), "closed", "Close goes through")

	assert.Same(t, Fetcher(inner), NewRateLimited(inner, 0), "no cap means no wrapper")
}
