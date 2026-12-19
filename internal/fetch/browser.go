package fetch

import (
	"context"
	"errors"
	"fmt"
	"strconv"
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
	// TabUses is how many pages a tab loads before it is closed, with its
	// incognito context, and a fresh one takes its slot. 0 means
	// DefaultTabUses.
	TabUses int
}

// DefaultTabUses retires a tab after this many loads. Whatever a page leaves
// behind in its renderer (timers, listeners, detached DOM, a script's heap)
// is gone when the tab is; a tab kept for a whole run kept all of it.
const DefaultTabUses = 50

// rendererHeapMB caps each renderer's JavaScript heap. A page whose scripts
// run away crashes its own tab (that load fails and the crawler retries it)
// instead of growing until the pod is killed for memory.
const rendererHeapMB = 512

// networkBufferBytes caps what Chrome keeps of responses for the Network
// domain, which is on only so a load can read its document's status. Nothing
// here ever asks for a response body.
const networkBufferBytes = 1 << 20

// BrowserFetcher loads pages in headless Chromium through rod, the Go
// counterpart of Puppeteer. Each fetch gets a page from a pool, each page in
// its own incognito context -- what puppeteer-cluster's CONCURRENCY_CONTEXT
// gave every task -- so cookies and storage never leak between pages.
type BrowserFetcher struct {
	browser *rod.Browser
	pool    rod.Pool[tab]
	tabUses int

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
	// Nothing here reads pixels: an image is only ever a URL in the DOM.
	"blink-settings": "imagesEnabled=false",
	"no-sandbox":     "",
	"js-flags":       fmt.Sprintf("--max-old-space-size=%d", rendererHeapMB),
}

type launcherFlag = flags.Flag

func NewBrowserFetcher(opts BrowserOptions) (*BrowserFetcher, error) {
	l := launcher.New().Headless(opts.Headless).Leakless(true)
	if opts.ExecutablePath != "" {
		l = l.Bin(opts.ExecutablePath)
	}
	pages := opts.Pages
	if pages < 1 {
		pages = 1
	}
	// One renderer per tab, plus room for the one a recycled tab is being
	// replaced by; without a limit Chrome may start one per site and frame.
	l = l.Set(launcherFlag("renderer-process-limit"), strconv.Itoa(pages+1))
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
	tabUses := opts.TabUses
	if tabUses < 1 {
		tabUses = DefaultTabUses
	}
	return &BrowserFetcher{browser: browser, pool: rod.NewPool[tab](pages), tabUses: tabUses}, nil
}

// tab is one pool slot: a page in its own incognito context, and how many
// loads it has served.
type tab struct {
	context *rod.Browser
	page    *rod.Page
	uses    int
}

func (f *BrowserFetcher) newTab() (*tab, error) {
	incognito, err := f.browser.Incognito()
	if err != nil {
		return nil, err
	}
	page, err := incognito.Page(proto.TargetCreateTarget{})
	if err != nil {
		_ = incognito.Close()
		return nil, err
	}
	// Network events stay on for the tab's life, so each load's status
	// listener neither enables nor (when it ends) disables them under the
	// next load's feet.
	buf := networkBufferBytes
	page.EnableDomain(&proto.NetworkEnable{MaxTotalBufferSize: &buf, MaxResourceBufferSize: &buf})
	return &tab{context: incognito, page: page}, nil
}

// close closes the page and disposes of its incognito context. Closing the
// page alone left the context, and everything in it, in the browser.
func (t *tab) close() {
	_ = t.page.Close()
	_ = t.context.Close()
}

func (f *BrowserFetcher) Fetch(ctx context.Context, url string, opts Options) (*Page, error) {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil, errors.New("browser has disconnected")
	}
	f.mu.Unlock()

	t, err := f.pool.Get(f.newTab)
	if err != nil {
		return nil, fmt.Errorf("opening a page: %w", err)
	}
	t.uses++
	healthy := true
	defer func() {
		if healthy && t.uses < f.tabUses {
			f.pool.Put(t)
			return
		}
		t.close()
		// Keep the pool's size: an empty slot is refilled on the next Get.
		f.pool.Put(nil)
	}()
	page := t.page

	p := page.Context(ctx)

	if err := (proto.EmulationSetScriptExecutionDisabled{Value: opts.htmlOnly()}).Call(page); err != nil {
		healthy = false
		return nil, fmt.Errorf("setting up the page for %s: %w", url, err)
	}
	if opts.htmlOnly() {
		stop, err := documentOnly(ctx, page)
		if err != nil {
			healthy = false
			return nil, fmt.Errorf("setting up the page for %s: %w", url, err)
		}
		defer stop()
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
	loadErr := load(p, url, timeout, opts.htmlOnly())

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

// load navigates to url and waits, up to timeout, for its load event. A
// page with scripts off is waited on through Chrome's own lifecycle event:
// rod's WaitLoad runs a helper script in the page, which never answers once
// scripts are off and requests are intercepted.
func load(p *rod.Page, url string, timeout time.Duration, scriptsOff bool) error {
	if !scriptsOff {
		if err := p.Timeout(timeout).Navigate(url); err != nil {
			return err
		}
		return p.Timeout(timeout).WaitLoad()
	}
	ctx, cancel := context.WithTimeout(p.GetContext(), timeout)
	defer cancel()
	waitLoad := p.Context(ctx).WaitNavigation(proto.PageLifecycleEventNameLoad)
	if err := p.Context(ctx).Navigate(url); err != nil {
		return err
	}
	waitLoad()
	return ctx.Err()
}

// documentOnly lets the page load its own document and fails every other
// request -- scripts, styles, images, fonts, frames, ads -- until stop is
// called. Redirects of the document are requests of the main frame too, so
// they pass.
func documentOnly(ctx context.Context, page *rod.Page) (stop func(), err error) {
	if err := (proto.FetchEnable{Patterns: []*proto.FetchRequestPattern{{URLPattern: "*"}}}).Call(page); err != nil {
		return nil, err
	}
	evCtx, cancel := context.WithCancel(ctx)
	// The handler answers on the page without evCtx: a request paused just
	// before stop must still be answered, or it would hang the next load.
	wait := page.Context(evCtx).EachEvent(func(e *proto.FetchRequestPaused) {
		if e.ResourceType == proto.NetworkResourceTypeDocument && e.FrameID == page.FrameID {
			_ = proto.FetchContinueRequest{RequestID: e.RequestID}.Call(page)
			return
		}
		_ = proto.FetchFailRequest{RequestID: e.RequestID, ErrorReason: proto.NetworkErrorReasonBlockedByClient}.Call(page)
	})
	done := make(chan struct{})
	go func() { wait(); close(done) }()
	return func() {
		cancel()
		<-done
		_ = proto.FetchDisable{}.Call(page)
	}, nil
}

func (f *BrowserFetcher) Close() error {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil
	}
	f.closed = true
	f.mu.Unlock()
	f.pool.Cleanup(func(t *tab) {
		if t != nil {
			t.close()
		}
	})
	return f.browser.Close()
}
