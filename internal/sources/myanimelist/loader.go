package myanimelist

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"

	"github.com/weeb-vip/anime-scraper-go/internal/crawler"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
)

// PageLoader loads a MAL page the way every handler needs it.
type PageLoader interface {
	// Load fetches url. A load that times out returns the partial page with a
	// warning logged (so the item shows as partial), as the Node scraper did.
	// MAL's "heavy access" interstitial is waited out and the page fetched
	// again, up to a limit; then Load returns ErrRestricted.
	Load(ctx context.Context, url string, opts fetch.Options) (*fetch.Page, error)
}

// PageRender is what MAL's pages need: nothing but their HTML. Every page the
// handlers read (rankings, season and "just added" lists, anime and manga
// pages, both cast lists, characters, people, episodes) is server-rendered,
// image URLs included (data-src), and parses the same from a plain GET as
// from a browser. Their scripts are ads, trackers and lazy-loading, and a
// browser that ran them held gigabytes over a long run.
const PageRender = fetch.RenderHTML

// ErrRestricted is MAL refusing us: its "heavy access" interstitial, its AWS
// WAF challenge, or an error status such as 403, 405 or 429.
var ErrRestricted = errors.New("MyAnimeList is refusing requests")

// interstitialText is the caption of MAL's "we are temporarily restricting
// site connections" page.
const interstitialText = "We are temporarily restricting site connections due to heavy access."

// Loader is the PageLoader over a fetch.Fetcher. One Loader serves a whole
// run, so its back-off is shared by every worker.
//
// When MAL refuses a request (the interstitial, the WAF challenge or an error
// status) every
// worker pauses, not just the one that saw it: the others would be refused
// too, and their requests are what keeps the block in place. The pause starts
// at Backoff and doubles with each refusal in a row; a page that loads resets
// it. After MaxBlocked refusals in a row the run stops (crawler.Fatal).
//
// It does not submit the interstitial's form or run the challenge's script:
// both are MAL asking automated clients to slow down, and the answer is to
// slow down.
type Loader struct {
	fetcher fetch.Fetcher
	log     logger.Logger
	// Render is MAL's page profile, given to every load that does not set
	// its own (see PageRender).
	Render fetch.Render
	// Backoff is the first pause after a refusal; it doubles each time.
	Backoff time.Duration
	// MaxRestricted is how many refusals one Load sits out for its page
	// before returning the error (the crawler retries the item later).
	MaxRestricted int
	// MaxBlocked is how many refusals in a row, across the run, stop it. 0
	// never stops the run: it waits a block out however long it lasts, and a
	// refused page goes straight back to the queue instead of sitting out
	// pauses inside its own item (see WaitForPause, which the crawler calls
	// between items).
	MaxBlocked int
	// MaxPause caps one pause; the doubling stops there. 0 is no cap.
	MaxPause time.Duration
	sleep    func(ctx context.Context, d time.Duration) error
	now      func() time.Time

	mu          sync.Mutex
	pausedUntil time.Time
	blocked     int
	stopped     error
}

func NewLoader(fetcher fetch.Fetcher, log logger.Logger) *Loader {
	return &Loader{
		fetcher: fetcher, log: log, Render: PageRender,
		Backoff: 35 * time.Second, MaxRestricted: 3, MaxBlocked: 6, MaxPause: 30 * time.Minute,
		sleep: sleepCtx, now: time.Now,
	}
}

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

func (l *Loader) Load(ctx context.Context, url string, opts fetch.Options) (*fetch.Page, error) {
	if opts.Render == fetch.RenderUnset {
		opts.Render = l.Render
	}
	for attempt := 0; ; attempt++ {
		if err := l.waitForPause(ctx); err != nil {
			return nil, err
		}
		page, err := l.fetcher.Fetch(ctx, url, opts)

		var refusal string
		var retryAfter time.Duration
		var status *fetch.StatusError
		switch {
		case err != nil && errors.Is(err, fetch.ErrNotFound):
			l.loaded()
			return nil, crawler.Permanent(err)
		case err != nil && errors.As(err, &status):
			refusal = fmt.Sprintf("HTTP %d", status.Status)
			retryAfter = status.RetryAfter
		case err != nil:
			return nil, err
		default:
			refusal = Restriction(page)
		}

		if refusal == "" {
			l.loaded()
			if page.Partial {
				l.log.Warn(ctx, "Page load timed out after %dms, continuing with partial data: %s", opts.LoadTimeoutMs(), url)
			} else {
				l.log.Debug(ctx, "Page loaded successfully: %s", url)
			}
			return page, nil
		}

		if stop := l.refused(ctx, refusal, url, retryAfter); stop != nil {
			return nil, stop
		}
		if attempt+1 >= l.MaxRestricted || l.MaxBlocked == 0 {
			return nil, fmt.Errorf("%w (%s) for %s", ErrRestricted, refusal, url)
		}
	}
}

// WaitForPause sits out a pause a refusal started, and fails once the run has
// been stopped. The crawler calls it before each item, so a long pause is not
// charged to an item's timeout.
func (l *Loader) WaitForPause(ctx context.Context) error { return l.waitForPause(ctx) }

// waitForPause sits out a pause another worker started, and fails once the
// run has been stopped.
func (l *Loader) waitForPause(ctx context.Context) error {
	for {
		l.mu.Lock()
		stopped := l.stopped
		wait := l.pausedUntil.Sub(l.now())
		l.mu.Unlock()
		if stopped != nil {
			return crawler.Fatal(stopped)
		}
		if wait <= 0 {
			return nil
		}
		if err := l.sleep(ctx, wait); err != nil {
			return err
		}
	}
}

// loaded resets the run of refusals.
func (l *Loader) loaded() {
	l.mu.Lock()
	l.blocked = 0
	l.mu.Unlock()
}

// refused records a refusal and pauses every worker, or stops the run after
// MaxBlocked in a row. A refusal that arrives while a pause is already on was
// a request sent before it, and neither counts nor extends it.
func (l *Loader) refused(ctx context.Context, refusal, url string, retryAfter time.Duration) error {
	l.mu.Lock()
	now := l.now()
	if l.stopped != nil {
		err := l.stopped
		l.mu.Unlock()
		return crawler.Fatal(err)
	}
	if now.Before(l.pausedUntil) {
		l.mu.Unlock()
		return nil
	}
	l.blocked++
	n := l.blocked
	if l.MaxBlocked > 0 && n > l.MaxBlocked {
		l.stopped = fmt.Errorf("%w: %d refusals in a row, the last %s for %s; stopping the run", ErrRestricted, n, refusal, url)
		err := l.stopped
		l.mu.Unlock()
		l.log.Error(ctx, "%s", err)
		return crawler.Fatal(err)
	}
	wait := l.pause(n)
	if retryAfter > wait {
		wait = retryAfter
	}
	l.pausedUntil = now.Add(wait)
	l.mu.Unlock()
	if l.MaxBlocked == 0 {
		l.log.Info(ctx, "MyAnimeList refused %s (%s); every worker pauses for %s (refusal %d in a row; the run waits it out)", url, refusal, wait, n)
	} else {
		l.log.Info(ctx, "MyAnimeList refused %s (%s); every worker pauses for %s (refusal %d of %d before the run stops)", url, refusal, wait, n, l.MaxBlocked)
	}
	return nil
}

// pause is the wait after the nth refusal in a row: Backoff, doubling, at
// most MaxPause.
func (l *Loader) pause(n int) time.Duration {
	wait := l.Backoff
	for i := 1; i < n && (l.MaxPause <= 0 || wait < l.MaxPause); i++ {
		wait *= 2
	}
	if l.MaxPause > 0 && wait > l.MaxPause {
		wait = l.MaxPause
	}
	return wait
}

// Restriction names the refusal page is, or is "" for a real page. MAL has
// two: its own heavy-access interstitial, and the AWS WAF challenge it has
// served since late 2026, a near-empty HTTP 202 page whose script proves the
// client is a browser and reloads. A 202 is below 400, so neither fetcher
// reports it as a status; read as a page it parses as an empty one, and the
// first Go manga backfill retried 7,000 of those against MAL for five hours.
// Like the interstitial, the challenge is waited out, never answered.
func Restriction(page *fetch.Page) string {
	if page == nil {
		return ""
	}
	if page.Status == http.StatusAccepted || isWAFChallenge(page) {
		return "the AWS WAF challenge"
	}
	if IsRestricted(page) {
		return "the heavy-access page"
	}
	return ""
}

// IsRestricted says whether page is MAL's heavy-access interstitial.
func IsRestricted(page *fetch.Page) bool {
	if page == nil || page.Doc == nil {
		return false
	}
	caption := page.Doc.Find(".display-submit .caption").First().Text()
	return strings.Contains(strings.Join(strings.Fields(caption), " "), interstitialText)
}

// isWAFChallenge spots the challenge by its script (window.gokuProps,
// awsWafCookieDomainList), for a fetcher that reports no status.
func isWAFChallenge(page *fetch.Page) bool {
	if page.Doc == nil {
		return false
	}
	found := false
	page.Doc.Find("script").EachWithBreak(func(_ int, s *goquery.Selection) bool {
		text := s.Text()
		found = strings.Contains(text, "gokuProps") || strings.Contains(text, "awsWafCookieDomainList")
		return !found
	})
	return found
}
