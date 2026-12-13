package fetch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/PuerkitoBio/goquery"
)

// HTTPFetcher loads pages with a plain GET. For static, server-rendered pages
// it is many times cheaper than a browser.
type HTTPFetcher struct {
	client    *http.Client
	userAgent string
}

func NewHTTPFetcher(userAgent string) *HTTPFetcher {
	return &HTTPFetcher{
		client:    &http.Client{Timeout: 5 * time.Minute},
		userAgent: userAgent,
	}
}

func (f *HTTPFetcher) Fetch(ctx context.Context, url string, opts Options) (*Page, error) {
	// The whole request, body included, gets the load timeout. Unlike the
	// browser there is no half-loaded DOM to fall back on, so a timeout here
	// is an error the crawler retries.
	ctx, cancel := context.WithTimeout(ctx, opts.loadTimeout()*4)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", f.userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := f.client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("page load timed out: %s", url)
		}
		return nil, err
	}
	defer resp.Body.Close()

	if err := statusErr(url, resp.StatusCode); err != nil {
		var se *StatusError
		if errors.As(err, &se) {
			se.RetryAfter = retryAfter(resp)
		}
		return nil, err
	}

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", url, err)
	}
	return &Page{URL: url, Doc: doc, Status: resp.StatusCode}, nil
}

func (f *HTTPFetcher) Close() error {
	f.client.CloseIdleConnections()
	return nil
}

// StatusError is an error response other than 404: the site refusing us
// (403, 405, 429) or failing (5xx). Either way the page is not there to read.
type StatusError struct {
	Status     int
	URL        string
	RetryAfter time.Duration
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("HTTP %d from %s", e.Status, e.URL)
}

func retryAfter(resp *http.Response) time.Duration {
	v := resp.Header.Get("Retry-After")
	if v == "" {
		return 0
	}
	if secs, err := time.ParseDuration(v + "s"); err == nil {
		return secs
	}
	if t, err := http.ParseTime(v); err == nil {
		return time.Until(t)
	}
	return 0
}

// statusErr maps an HTTP status to the fetch error for it: nil for a page
// (or an unknown status, 0), ErrNotFound for 404, a StatusError otherwise.
func statusErr(url string, status int) error {
	switch {
	case status < 400:
		return nil
	case status == http.StatusNotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, url)
	default:
		return &StatusError{Status: status, URL: url}
	}
}
