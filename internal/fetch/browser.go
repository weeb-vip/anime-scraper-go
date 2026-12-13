package fetch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/launcher/flags"
	"github.com/go-rod/rod/lib/proto"
)

// BrowserOptions configure the headless browser.
type BrowserOptions struct {
	// ExecutablePath is the Chromium binary; empty lets rod find or fetch one.
	ExecutablePath string
	Headless       bool
	// Pages is how many pages may load at once: the crawler's concurrency.
	Pages int
}

// BrowserFetcher loads pages in headless Chromium through rod, the Go
// counterpart of Puppeteer. Each fetch gets a page from a pool, each page in
// its own incognito context -- what puppeteer-cluster's CONCURRENCY_CONTEXT
// gave every task -- so cookies and storage never leak between pages.
type BrowserFetcher struct {
	browser *rod.Browser
	pool    rod.Pool[rod.Page]

	mu     sync.Mutex
	closed bool
}

// The Node scraper's launch flags, minus the fixed remote-debugging port.
var chromiumFlags = map[string]string{
	"window-size":           "1400,900",
	"disable-gpu":           "",
	"disable-dev-shm-usage": "",
	"disable-extensions":    "",
	"disable-plugins":       "",
	"disable-features":      "IsolateOrigins,site-per-process",
	"blink-settings":        "imagesEnabled=true",
	"no-sandbox":            "",
}

type launcherFlag = flags.Flag

func NewBrowserFetcher(opts BrowserOptions) (*BrowserFetcher, error) {
	l := launcher.New().Headless(opts.Headless).Leakless(true)
	if opts.ExecutablePath != "" {
		l = l.Bin(opts.ExecutablePath)
	}
	for flag, value := range chromiumFlags {
		if value == "" {
			l = l.Set(launcherFlag(flag))
		} else {
			l = l.Set(launcherFlag(flag), value)
		}
	}
	controlURL, err := l.Launch()
	if err != nil {
		return nil, fmt.Errorf("launching chromium: %w", err)
	}
	browser := rod.New().ControlURL(controlURL)
	if err := browser.Connect(); err != nil {
		return nil, fmt.Errorf("connecting to chromium: %w", err)
	}
	pages := opts.Pages
	if pages < 1 {
		pages = 1
	}
	return &BrowserFetcher{browser: browser, pool: rod.NewPagePool(pages)}, nil
}

func (f *BrowserFetcher) newPage() (*rod.Page, error) {
	incognito, err := f.browser.Incognito()
	if err != nil {
		return nil, err
	}
	page, err := incognito.Page(proto.TargetCreateTarget{})
	if err != nil {
		return nil, err
	}
	// Network events stay on for the tab's life, so each load's status
	// listener neither enables nor (when it ends) disables them under the
	// next load's feet.
	page.EnableDomain(&proto.NetworkEnable{})
	return page, nil
}

func (f *BrowserFetcher) Fetch(ctx context.Context, url string, opts Options) (*Page, error) {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil, errors.New("browser has disconnected")
	}
	f.mu.Unlock()

	page, err := f.pool.Get(f.newPage)
	if err != nil {
		return nil, fmt.Errorf("opening a page: %w", err)
	}
	healthy := true
	defer func() {
		if healthy {
			f.pool.Put(page)
			return
		}
		_ = page.Close()
		// Keep the pool's size: an empty slot is refilled on the next Get.
		f.pool.Put(nil)
	}()

	p := page.Context(ctx)

	var router *rod.HijackRouter
	if opts.BlockScripts {
		router = p.HijackRequests()
		_ = router.Add("*", "", func(h *rod.Hijack) {
			if strings.HasSuffix(h.Request.URL().Path, ".js") {
				h.Response.Fail(proto.NetworkErrorReasonBlockedByClient)
				return
			}
			h.ContinueRequest(&proto.FetchContinueRequest{})
		})
		go router.Run()
		defer func() { _ = router.Stop() }()
	}

	// The main document's HTTP status. A navigation "succeeds" whatever the
	// status, so without this an error page reads like an empty page.
	statusCtx, stopStatus := context.WithCancel(ctx)
	defer stopStatus()
	status := make(chan int, 1)
	waitStatus := page.Context(statusCtx).EachEvent(func(e *proto.NetworkResponseReceived) bool {
		if e.Type != proto.NetworkResourceTypeDocument || e.FrameID != page.FrameID {
			return false
		}
		status <- e.Response.Status
		return true
	})
	statusDone := make(chan struct{})
	go func() { waitStatus(); close(statusDone) }()
	defer func() { stopStatus(); <-statusDone }()

	partial := false
	timeout := opts.loadTimeout()
	loadErr := p.Timeout(timeout).Navigate(url)
	if loadErr == nil {
		loadErr = p.Timeout(timeout).WaitLoad()
	}

	// An error status wins over the navigation error it can cause (Chrome
	// fails the navigation outright for an error response with no body).
	code := 0
	select {
	case code = <-status:
	default:
	}
	if err := statusErr(url, code); err != nil {
		return nil, err
	}

	if loadErr != nil {
		if ctx.Err() != nil {
			healthy = false
			return nil, ctx.Err()
		}
		if !errors.Is(loadErr, context.DeadlineExceeded) {
			healthy = false
			return nil, fmt.Errorf("loading %s: %w", url, loadErr)
		}
		// Timed out: carry on with whatever has loaded.
		partial = true
	}

	html, err := p.Timeout(30 * time.Second).HTML()
	if err != nil {
		healthy = false
		return nil, fmt.Errorf("reading %s: %w", url, err)
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(html))
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", url, err)
	}
	return &Page{URL: url, Doc: doc, Partial: partial, Status: code}, nil
}

func (f *BrowserFetcher) Close() error {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil
	}
	f.closed = true
	f.mu.Unlock()
	f.pool.Cleanup(func(p *rod.Page) {
		if p != nil {
			_ = p.Close()
		}
	})
	return f.browser.Close()
}
