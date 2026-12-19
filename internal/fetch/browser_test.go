package fetch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-rod/rod/lib/proto"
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

	page, err := f.Fetch(ctx, srv.URL+"/ok", Options{Render: RenderHTML})
	require.NoError(t, err)
	assert.Equal(t, 200, page.Status)
	assert.Equal(t, "Bebop", page.Doc.Find("h1").Text())
	assert.EqualValues(t, 0, scripts.Load(), ".js is not loaded for an HTML-only page")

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

// A site that records every request, for the render tests.
func resourceSite(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/page":
			_, _ = w.Write([]byte(`<html><head>
<link rel="stylesheet" href="/style.css"><script src="/app.js"></script>
<script>document.addEventListener("DOMContentLoaded", function(){ document.querySelector("h1").textContent = "rendered" })</script>
</head><body><h1>served</h1><img src="/cover.jpg" data-src="/cover-lazy.jpg"><iframe src="/ad"></iframe></body></html>`))
		case "/old":
			http.Redirect(w, r, "/page", http.StatusFound)
		case "/app.js":
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte(`window.loaded = 1`))
		case "/ad":
			_, _ = w.Write([]byte(`<html><body>ad</body></html>`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), paths...)
	}
}

func TestBrowserFetcherHTMLOnlyLoadsJustTheDocument(t *testing.T) {
	srv, requested := resourceSite(t)
	f, err := NewBrowserFetcher(BrowserOptions{ExecutablePath: chromium(t), Headless: true, Pages: 1})
	require.NoError(t, err)
	defer f.Close()

	page, err := f.Fetch(context.Background(), srv.URL+"/old", Options{Render: RenderHTML})
	require.NoError(t, err)
	assert.Equal(t, "served", page.Doc.Find("h1").Text(), "no script ran, inline ones included")
	assert.Equal(t, "/cover-lazy.jpg", page.Doc.Find("img").AttrOr("data-src", ""), "the markup is all there")
	assert.Equal(t, []string{"/old", "/page"}, requested(), "the document and its redirect, nothing else")

	// The same tab, asked for a full render next, runs the page's scripts.
	page, err = f.Fetch(context.Background(), srv.URL+"/page", Options{Render: RenderFull})
	require.NoError(t, err)
	assert.Equal(t, "rendered", page.Doc.Find("h1").Text())
	assert.Contains(t, requested(), "/app.js")
	assert.Contains(t, requested(), "/ad")
}

func TestBrowserFetcherRetiresTabsAndTheirContexts(t *testing.T) {
	srv, _ := resourceSite(t)
	f, err := NewBrowserFetcher(BrowserOptions{ExecutablePath: chromium(t), Headless: true, Pages: 2, TabUses: 2})
	require.NoError(t, err)
	defer f.Close()

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.Fetch(context.Background(), srv.URL+"/page", Options{Render: RenderHTML})
			assert.NoError(t, err)
		}()
	}
	wg.Wait()

	contexts, err := proto.TargetGetBrowserContexts{}.Call(f.browser)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(contexts.BrowserContextIDs), 2, "a retired tab takes its incognito context with it")
	targets, err := proto.TargetGetTargets{}.Call(f.browser)
	require.NoError(t, err)
	pages := 0
	for _, ti := range targets.TargetInfos {
		if ti.Type == proto.TargetTargetInfoTypePage && ti.BrowserContextID != "" {
			pages++
		}
	}
	assert.LessOrEqual(t, pages, 2)
}

func TestBrowserFetcherClosesTheContextOfAFailedTab(t *testing.T) {
	srv, _ := resourceSite(t)
	f, err := NewBrowserFetcher(BrowserOptions{ExecutablePath: chromium(t), Headless: true, Pages: 1})
	require.NoError(t, err)
	defer f.Close()

	for i := 0; i < 3; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := f.Fetch(ctx, srv.URL+"/page", Options{Render: RenderHTML})
		require.Error(t, err)
	}
	_, err = f.Fetch(context.Background(), srv.URL+"/page", Options{Render: RenderHTML})
	require.NoError(t, err)

	contexts, err := proto.TargetGetBrowserContexts{}.Call(f.browser)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(contexts.BrowserContextIDs), 1)
}

func TestBrowserFetcherHTMLOnlyTimeoutIsPartial(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body><h1>first half</h1>`))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer srv.Close()
	f, err := NewBrowserFetcher(BrowserOptions{ExecutablePath: chromium(t), Headless: true, Pages: 1})
	require.NoError(t, err)
	defer f.Close()

	page, err := f.Fetch(context.Background(), srv.URL, Options{Render: RenderHTML, LoadTimeout: 700 * time.Millisecond})
	require.NoError(t, err)
	assert.True(t, page.Partial)
	assert.Equal(t, "first half", page.Doc.Find("h1").Text())
}
