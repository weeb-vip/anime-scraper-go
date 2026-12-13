// Package httpapi is a small JSON-over-HTTP client for catalog sources that
// are plain REST APIs (MangaUpdates, MangaDex). It keeps one request budget
// across every caller and backs off the way the MAL loader and the AniList
// client do: a refusal (429, 403) pauses every caller, doubling with each
// refusal in a row; 5xx and network errors are retried with a doubling wait;
// MaxRefusals failures in a row stop the run with catalog.ErrStopRun.
//
// The AniList client predates this package and keeps its own copy of the
// logic (it also follows AniList's X-RateLimit-* budget headers).
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
)

// UserAgent identifies us plainly to the APIs (MangaDex requires a real,
// unspoofed User-Agent).
const UserAgent = "weeb-vip-anime-scraper/1.0 (+https://github.com/weeb-vip/anime-scraper-go)"

// ErrNotFound is a 404 answer.
var ErrNotFound = errors.New("not found")

// NotFoundError is a 404 with its body, so a source can tell its own "no
// such title" answer from any other 404 (a proxy's, a moved route's). It
// is ErrNotFound to errors.Is.
type NotFoundError struct {
	Name, Path string
	Body       []byte
}

func (e *NotFoundError) Error() string { return fmt.Sprintf("%s: %s: %s", e.Name, e.Path, ErrNotFound) }
func (e *NotFoundError) Unwrap() error { return ErrNotFound }

// Client is one API's client.
type Client struct {
	// Name is the API's name in logs and errors ("MangaUpdates").
	Name    string
	BaseURL string
	HTTP    *http.Client
	Log     logger.Logger
	// MaxRefusals is how many refusals (429/403, or a request that still
	// failed after its 5xx retries) in a row stop the run.
	MaxRefusals int
	// MaxServerErrors is how many 5xx or network errors one request retries,
	// waiting ServerBackoff, doubling, between them.
	MaxServerErrors int
	ServerBackoff   time.Duration
	// RefusalBackoff is the pause after a first refusal without a usable
	// Retry-After; it doubles with each refusal in a row.
	RefusalBackoff time.Duration

	limiter   *rate.Limiter
	perMinute int
	sleep     func(ctx context.Context, d time.Duration) error
	now       func() time.Time

	mu          sync.Mutex
	pausedUntil time.Time
	refusals    int
	stopped     error
}

// New builds a client allowed perMinute requests a minute.
func New(name, baseURL string, perMinute int, log logger.Logger) *Client {
	if perMinute <= 0 {
		perMinute = 1
	}
	return &Client{
		Name:            name,
		BaseURL:         strings.TrimRight(baseURL, "/"),
		HTTP:            &http.Client{Timeout: 30 * time.Second},
		Log:             log,
		MaxRefusals:     5,
		MaxServerErrors: 4,
		ServerBackoff:   2 * time.Second,
		RefusalBackoff:  time.Minute,
		limiter:         rate.NewLimiter(rate.Limit(float64(perMinute)/60), 1),
		perMinute:       perMinute,
		sleep:           sleepCtx,
		now:             time.Now,
	}
}

// PerMinute is the configured budget.
func (c *Client) PerMinute() int { return c.perMinute }

// SetClock replaces the clock and sleep (tests).
func (c *Client) SetClock(now func() time.Time, sleep func(context.Context, time.Duration) error) {
	c.now, c.sleep = now, sleep
}

// Unlimited removes the request budget (tests).
func (c *Client) Unlimited() { c.limiter = rate.NewLimiter(rate.Inf, 1) }

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Get fetches path (with query) and returns the 200 body.
func (c *Client) Get(ctx context.Context, path string, query url.Values) ([]byte, error) {
	return c.Do(ctx, http.MethodGet, path, query, nil)
}

// Post sends body as JSON and returns the 200 body.
func (c *Client) Post(ctx context.Context, path string, body any) ([]byte, error) {
	return c.Do(ctx, http.MethodPost, path, nil, body)
}

// Do runs one request through the budget and the back-off. A 404 is
// ErrNotFound (wrapped); a stopped run is catalog.ErrStopRun (wrapped).
func (c *Client) Do(ctx context.Context, method, path string, query url.Values, body any) ([]byte, error) {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	target := c.BaseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	serverErrors := 0
	for {
		if err := c.waitForPause(ctx); err != nil {
			return nil, err
		}
		if err := c.limiter.Wait(ctx); err != nil {
			return nil, err
		}
		status, header, resp, err := c.send(ctx, method, target, payload)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			serverErrors++
			if serverErrors > c.MaxServerErrors {
				return nil, c.failed(ctx, err.Error())
			}
			if err := c.serverBackoff(ctx, serverErrors, err.Error()); err != nil {
				return nil, err
			}
			continue
		}
		switch {
		case status == http.StatusOK:
			c.answered()
			return resp, nil
		case status == http.StatusNotFound:
			c.answered()
			return nil, &NotFoundError{Name: c.Name, Path: path, Body: resp}
		case status == http.StatusTooManyRequests || status == http.StatusForbidden:
			wait := retryAfter(header, c.now())
			if err := c.refused(ctx, fmt.Sprintf("HTTP %d", status), wait); err != nil {
				return nil, err
			}
		case status >= 500:
			serverErrors++
			what := fmt.Sprintf("HTTP %d", status)
			if serverErrors > c.MaxServerErrors {
				return nil, c.failed(ctx, what)
			}
			if err := c.serverBackoff(ctx, serverErrors, what); err != nil {
				return nil, err
			}
		default:
			c.answered()
			return nil, fmt.Errorf("%s: %s %s: HTTP %d: %s", c.Name, method, path, status, snippet(resp))
		}
	}
}

func (c *Client) send(ctx context.Context, method, target string, payload []byte) (int, http.Header, []byte, error) {
	var rd io.Reader
	if payload != nil {
		rd = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return 0, nil, nil, err
	}
	return resp.StatusCode, resp.Header, data, nil
}

func snippet(b []byte) string {
	s := strings.Join(strings.Fields(string(b)), " ")
	if len(s) > 200 {
		s = s[:197] + "..."
	}
	return s
}

func (c *Client) serverBackoff(ctx context.Context, n int, what string) error {
	wait := c.ServerBackoff << (n - 1)
	c.Log.Info(ctx, "%s answered %s; retrying in %s (%d of %d)", c.Name, what, wait, n, c.MaxServerErrors)
	return c.sleep(ctx, wait)
}

// retryAfter reads Retry-After (seconds) or MangaDex's X-RateLimit-Retry-After
// (a unix time); 0 when neither is usable.
func retryAfter(h http.Header, now time.Time) time.Duration {
	if s, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After"))); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	if at, err := strconv.ParseInt(strings.TrimSpace(h.Get("X-RateLimit-Retry-After")), 10, 64); err == nil {
		if d := time.Unix(at, 0).Sub(now); d > 0 && d < time.Hour {
			return d
		}
	}
	return 0
}

func (c *Client) waitForPause(ctx context.Context) error {
	for {
		c.mu.Lock()
		stopped := c.stopped
		wait := c.pausedUntil.Sub(c.now())
		c.mu.Unlock()
		if stopped != nil {
			return stopped
		}
		if wait <= 0 {
			return nil
		}
		if err := c.sleep(ctx, wait); err != nil {
			return err
		}
	}
}

func (c *Client) answered() {
	c.mu.Lock()
	c.refusals = 0
	c.mu.Unlock()
}

// failed counts a request that ran out of 5xx retries as a refusal: an API
// that keeps failing (MangaDex's maintenance page is a 503) stops the run
// rather than being asked for every remaining title.
func (c *Client) failed(ctx context.Context, what string) error {
	if err := c.refused(ctx, what+" after retries", 0); err != nil {
		return err
	}
	return fmt.Errorf("%s: %s after %d tries", c.Name, what, c.MaxServerErrors+1)
}

// refused pauses every caller (at least RefusalBackoff, doubling with each
// refusal in a row, longer when the API says so), or stops the run after
// MaxRefusals.
func (c *Client) refused(ctx context.Context, what string, wait time.Duration) error {
	c.mu.Lock()
	if c.stopped != nil {
		err := c.stopped
		c.mu.Unlock()
		return err
	}
	c.refusals++
	n := c.refusals
	if n > c.MaxRefusals {
		c.stopped = fmt.Errorf("%w: %s refused %d requests in a row (last %s)", catalog.ErrStopRun, c.Name, n, what)
		err := c.stopped
		c.mu.Unlock()
		c.Log.Error(ctx, "%s", err)
		return err
	}
	if doubled := c.RefusalBackoff << (n - 1); doubled > wait {
		wait = doubled
	}
	if until := c.now().Add(wait); until.After(c.pausedUntil) {
		c.pausedUntil = until
	}
	c.mu.Unlock()
	c.Log.Info(ctx, "%s refused a request (%s); pausing %s (refusal %d of %d before the run stops)", c.Name, what, wait, n, c.MaxRefusals)
	return nil
}
