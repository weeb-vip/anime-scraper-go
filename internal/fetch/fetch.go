// Package fetch loads pages for the scrape handlers.
//
// Handlers never touch a browser or an HTTP client directly: they ask a
// Fetcher for a URL and get back the page as a parsed document. Which one runs
// is configuration -- a headless browser for pages that need JavaScript (and
// the Node scraper's behaviour), or a plain GET for static ones -- and the
// parsing code is the same either way.
package fetch

import (
	"context"
	"errors"
	"time"

	"github.com/PuerkitoBio/goquery"
)

// Page is a loaded page.
type Page struct {
	// URL is the URL asked for.
	URL string
	// Doc is the page's DOM: the rendered DOM from a browser, the response
	// body from HTTP.
	Doc *goquery.Document
	// Partial is set when the load timed out and Doc is what had arrived by
	// then. Handlers carry on with it, as the Node scraper did, and log a
	// warning so the item shows as partial.
	Partial bool
	// Status is the HTTP status, when known (0 from the browser).
	Status int
}

// Options tune one fetch.
type Options struct {
	// LoadTimeout is how long to wait for the page to load before carrying on
	// with what has arrived. 0 means DefaultLoadTimeout.
	LoadTimeout time.Duration
	// Render is what the page needs to be read. RenderUnset leaves it to the
	// source (each source's loader fills in its own); a fetcher that is given
	// RenderUnset treats it as RenderFull.
	Render Render
}

// Render says what loading a page takes for its content to be there.
type Render int

const (
	// RenderUnset: the caller did not say. Sources fill in their profile;
	// fetchers read it as RenderFull.
	RenderUnset Render = iota
	// RenderHTML: the page is server-rendered, so its HTML is everything a
	// parser reads. Nothing else is loaded: no scripts run, and no image,
	// stylesheet, font, frame or ad is fetched. Over HTTP it is one GET.
	RenderHTML
	// RenderFull: the page's scripts build what is read, so it is loaded as
	// a browser would load it.
	RenderFull
)

func (r Render) String() string {
	switch r {
	case RenderHTML:
		return "html"
	case RenderFull:
		return "full"
	default:
		return "unset"
	}
}

// htmlOnly says whether a fetch needs nothing but the document.
func (o Options) htmlOnly() bool { return o.Render == RenderHTML }

// DefaultLoadTimeout matches the Node scraper's gotoWithTimeout.
const DefaultLoadTimeout = 15 * time.Second

// ErrNotFound is a 404: the page is gone, and retrying will not bring it back.
var ErrNotFound = errors.New("page not found (404)")

// Fetcher loads pages. Implementations are safe for concurrent use.
type Fetcher interface {
	Fetch(ctx context.Context, url string, opts Options) (*Page, error)
	// Close releases the browser or connections.
	Close() error
}

func (o Options) loadTimeout() time.Duration {
	if o.LoadTimeout <= 0 {
		return DefaultLoadTimeout
	}
	return o.LoadTimeout
}

// LoadTimeoutMs is the effective load timeout in milliseconds, for messages.
func (o Options) LoadTimeoutMs() int64 { return o.loadTimeout().Milliseconds() }
