// Package anilist is the AniList source: a GraphQL client that keeps to
// AniList's rate limit, and the mapping of its Media to catalog records.
package anilist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
)

// Endpoint is AniList's GraphQL API. Public queries need no auth.
const Endpoint = "https://graphql.anilist.co"

// Rate limits, from https://docs.anilist.co/guide/rate-limiting (read
// 2026-12-13):
//
//   - "The AniList API has a rate limit of 90 requests per minute", reported
//     in X-RateLimit-Limit and X-RateLimit-Remaining;
//   - "The API is currently in a degraded state and is limited to 30 requests
//     per minute" (responses then say X-RateLimit-Limit: 30);
//   - going over earns "a 1 minute timeout"; requests during it get 429 with
//     Retry-After (seconds) and X-RateLimit-Reset (unix time);
//   - a burst limiter sits on top, so requests are spread, not bunched.
//
// DefaultPerMinute stays under the degraded 30, and the client lowers its
// rate further whenever X-RateLimit-Limit says the budget is smaller than
// configured. MaxPerMinute keeps a configured rate well under the full 90.
const (
	DefaultPerMinute = 25
	MaxPerMinute     = 60
)

// ErrNotFound is AniList answering 404 (no Media with that id).
var ErrNotFound = errors.New("anilist: not found")

// Client posts GraphQL queries to AniList, one at a time through a shared
// limiter, and backs off the way the MAL loader does: a refusal (429, 403)
// pauses every caller; MaxRefusals in a row stop the run.
type Client struct {
	Endpoint string
	HTTP     *http.Client
	Log      logger.Logger
	// MaxRefusals is how many refusals in a row stop the run.
	MaxRefusals int
	// MaxServerErrors is how many 5xx answers one request retries, waiting
	// ServerBackoff, doubling, between them.
	MaxServerErrors int
	ServerBackoff   time.Duration
	// RefusalBackoff is the pause after a refusal without Retry-After.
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

// NewClient builds a client allowed perMinute requests a minute (0 means
// DefaultPerMinute; capped at MaxPerMinute).
func NewClient(perMinute int, log logger.Logger) *Client {
	if perMinute <= 0 {
		perMinute = DefaultPerMinute
	}
	if perMinute > MaxPerMinute {
		perMinute = MaxPerMinute
	}
	return &Client{
		Endpoint:        Endpoint,
		HTTP:            &http.Client{Timeout: 30 * time.Second},
		Log:             log,
		MaxRefusals:     5,
		MaxServerErrors: 4,
		ServerBackoff:   2 * time.Second,
		RefusalBackoff:  time.Minute,
		limiter:         rate.NewLimiter(perMinuteLimit(perMinute), 1),
		perMinute:       perMinute,
		sleep:           sleepCtx,
		now:             time.Now,
	}
}

// PerMinute is the configured budget.
func (c *Client) PerMinute() int { return c.perMinute }

func perMinuteLimit(n int) rate.Limit { return rate.Limit(float64(n) / 60) }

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

type gqlError struct {
	Message string `json:"message"`
	Status  int    `json:"status"`
}

type gqlResponse struct {
	Data   json.RawMessage `json:"data"`
	Errors []gqlError      `json:"errors"`
}

func (r gqlResponse) errorText() string {
	msgs := make([]string, 0, len(r.Errors))
	for _, e := range r.Errors {
		msgs = append(msgs, e.Message)
	}
	return strings.Join(msgs, "; ")
}

// Query runs one query and returns its data.
func (c *Client) Query(ctx context.Context, query string, vars map[string]any) (json.RawMessage, error) {
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return nil, err
	}
	serverErrors := 0
	for {
		if err := c.waitForPause(ctx); err != nil {
			return nil, err
		}
		if err := c.limiter.Wait(ctx); err != nil {
			return nil, err
		}
		status, header, resp, err := c.post(ctx, body)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// A network error is retried like a 5xx.
			serverErrors++
			if serverErrors > c.MaxServerErrors {
				return nil, fmt.Errorf("anilist: %w", err)
			}
			if err := c.serverBackoff(ctx, serverErrors, err.Error()); err != nil {
				return nil, err
			}
			continue
		}
		c.observeLimit(ctx, header)

		switch {
		case status == http.StatusOK:
			var r gqlResponse
			if err := json.Unmarshal(resp, &r); err != nil {
				return nil, fmt.Errorf("anilist: decoding response: %w", err)
			}
			c.answered()
			if len(r.Errors) > 0 && (len(r.Data) == 0 || string(r.Data) == "null") {
				return nil, fmt.Errorf("anilist: %s", r.errorText())
			}
			return r.Data, nil
		case status == http.StatusNotFound:
			c.answered()
			return nil, ErrNotFound
		case status == http.StatusTooManyRequests || status == http.StatusForbidden:
			wait := retryAfter(header, c.now())
			if wait <= 0 {
				wait = c.RefusalBackoff
			}
			if err := c.refused(ctx, status, wait); err != nil {
				return nil, err
			}
		case status >= 500:
			serverErrors++
			if serverErrors > c.MaxServerErrors {
				return nil, fmt.Errorf("anilist: HTTP %d after %d tries", status, serverErrors)
			}
			if err := c.serverBackoff(ctx, serverErrors, fmt.Sprintf("HTTP %d", status)); err != nil {
				return nil, err
			}
		default:
			var r gqlResponse
			_ = json.Unmarshal(resp, &r)
			c.answered()
			return nil, fmt.Errorf("anilist: HTTP %d: %s", status, r.errorText())
		}
	}
}

func (c *Client) post(ctx context.Context, body []byte) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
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

func (c *Client) serverBackoff(ctx context.Context, n int, what string) error {
	wait := c.ServerBackoff << (n - 1)
	c.Log.Info(ctx, "AniList answered %s; retrying in %s (%d of %d)", what, wait, n, c.MaxServerErrors)
	return c.sleep(ctx, wait)
}

// observeLimit follows the rate-limit headers: it lowers the request rate when
// AniList's limit is below ours, and pauses until the window resets when the
// remaining budget runs out.
func (c *Client) observeLimit(ctx context.Context, h http.Header) {
	if limit, err := strconv.Atoi(h.Get("X-RateLimit-Limit")); err == nil && limit > 0 {
		// Keep a sixth of AniList's budget in reserve for the burst limiter.
		safe := limit * 5 / 6
		if safe < 1 {
			safe = 1
		}
		if safe < c.perMinute && c.limiter.Limit() > perMinuteLimit(safe) {
			c.limiter.SetLimit(perMinuteLimit(safe))
			c.Log.Info(ctx, "AniList's limit is %d requests a minute; slowing to %d", limit, safe)
		}
	}
	remaining, err := strconv.Atoi(h.Get("X-RateLimit-Remaining"))
	if err != nil || remaining > 1 {
		return
	}
	wait := time.Minute
	if reset, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		if d := time.Unix(reset, 0).Sub(c.now()); d > 0 && d < 2*time.Minute {
			wait = d
		}
	}
	c.mu.Lock()
	if until := c.now().Add(wait); until.After(c.pausedUntil) {
		c.pausedUntil = until
	}
	c.mu.Unlock()
	c.Log.Info(ctx, "AniList rate-limit budget used up (%d left); pausing %s", remaining, wait)
}

func retryAfter(h http.Header, now time.Time) time.Duration {
	if s, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After"))); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	if reset, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		if d := time.Unix(reset, 0).Sub(now); d > 0 {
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

// refused pauses every caller for wait (doubling with each refusal in a row),
// or stops the run after MaxRefusals.
func (c *Client) refused(ctx context.Context, status int, wait time.Duration) error {
	c.mu.Lock()
	if c.stopped != nil {
		err := c.stopped
		c.mu.Unlock()
		return err
	}
	c.refusals++
	n := c.refusals
	if n > c.MaxRefusals {
		c.stopped = fmt.Errorf("%w: AniList refused %d requests in a row (last HTTP %d)", catalog.ErrStopRun, n, status)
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
	c.Log.Info(ctx, "AniList refused a request (HTTP %d); pausing %s (refusal %d of %d before the run stops)", status, wait, n, c.MaxRefusals)
	return nil
}
