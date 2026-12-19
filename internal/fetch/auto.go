package fetch

import (
	"context"
	"errors"
	"sync"
)

// AutoFetcher picks the cheapest fetcher that can read each page: a
// server-rendered page (RenderHTML) is a plain GET, anything else goes to a
// headless browser. The browser is started on the first page that needs it,
// so a run over a server-rendered site never starts one.
type AutoFetcher struct {
	html       Fetcher
	newBrowser func() (Fetcher, error)

	mu      sync.Mutex
	browser Fetcher
	closed  bool
}

// NewAutoFetcher serves RenderHTML pages with html and every other page with
// the browser newBrowser starts, once, when it is first needed.
func NewAutoFetcher(html Fetcher, newBrowser func() (Fetcher, error)) *AutoFetcher {
	return &AutoFetcher{html: html, newBrowser: newBrowser}
}

func (f *AutoFetcher) Fetch(ctx context.Context, url string, opts Options) (*Page, error) {
	if opts.htmlOnly() {
		return f.html.Fetch(ctx, url, opts)
	}
	b, err := f.startBrowser()
	if err != nil {
		return nil, err
	}
	return b.Fetch(ctx, url, opts)
}

// startBrowser returns the browser, starting it if this is the first page
// that needs one. A failed start is not kept: the next page tries again.
func (f *AutoFetcher) startBrowser() (Fetcher, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, errors.New("fetcher is closed")
	}
	if f.browser == nil {
		b, err := f.newBrowser()
		if err != nil {
			return nil, err
		}
		f.browser = b
	}
	return f.browser, nil
}

func (f *AutoFetcher) Close() error {
	f.mu.Lock()
	f.closed = true
	b := f.browser
	f.mu.Unlock()
	errs := []error{f.html.Close()}
	if b != nil {
		errs = append(errs, b.Close())
	}
	return errors.Join(errs...)
}
