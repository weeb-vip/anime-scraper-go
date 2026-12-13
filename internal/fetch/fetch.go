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
	// BlockScripts stops the browser loading .js files. MAL pages are
	// server-rendered; their scripts only slow the load down.
	BlockScripts bool
}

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
