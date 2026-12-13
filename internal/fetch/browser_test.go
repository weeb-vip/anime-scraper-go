package fetch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// chromium finds a browser to test with: PUPPETEER_EXECUTABLE_PATH, or the
// usual macOS and Linux paths. Without one the test is skipped.
func chromium(t *testing.T) string {
	t.Helper()
	for _, p := range []string{
		os.Getenv("PUPPETEER_EXECUTABLE_PATH"),
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/usr/bin/chromium-browser",
		"/usr/bin/chromium",
		"/usr/bin/google-chrome",
	} {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	t.Skip("no Chromium to test with")
	return ""
}

func TestBrowserFetcherReportsTheDocumentStatus(t *testing.T) {
	var scripts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte(`<html><head><script src="/app.js"></script></head><body><h1>Bebop</h1></body></html>`))
		case "/app.js":
			scripts.Add(1)
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte(`document.title = "ran"`))
		case "/blocked":
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write([]byte(`<html><body>Access denied</body></html>`))
		case "/busy":
			w.WriteHeader(http.StatusTooManyRequests)
		case "/gone":
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	f, err := NewBrowserFetcher(BrowserOptions{ExecutablePath: chromium(t), Headless: true, Pages: 2})
	require.NoError(t, err)
	defer f.Close()
	ctx := context.Background()

	page, err := f.Fetch(ctx, srv.URL+"/ok", Options{BlockScripts: true})
	require.NoError(t, err)
	assert.Equal(t, 200, page.Status)
	assert.Equal(t, "Bebop", page.Doc.Find("h1").Text())
	assert.EqualValues(t, 0, scripts.Load(), ".js is blocked")

	var status *StatusError
	_, err = f.Fetch(ctx, srv.URL+"/blocked", Options{})
	require.ErrorAs(t, err, &status, "a block page is an error, not an empty page")
	assert.Equal(t, 405, status.Status)

	_, err = f.Fetch(ctx, srv.URL+"/busy", Options{})
	require.ErrorAs(t, err, &status)
	assert.Equal(t, 429, status.Status)

	_, err = f.Fetch(ctx, srv.URL+"/gone", Options{})
	assert.ErrorIs(t, err, ErrNotFound)

	// The tab that saw errors is reused cleanly.
	page, err = f.Fetch(ctx, srv.URL+"/ok", Options{})
	require.NoError(t, err)
	assert.Equal(t, 200, page.Status)
}
