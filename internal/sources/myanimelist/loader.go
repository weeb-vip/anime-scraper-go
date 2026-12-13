package myanimelist

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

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

// ErrRestricted is MAL refusing us with its "heavy access" interstitial.
var ErrRestricted = errors.New("MAL is restricting connections (heavy access page); backing off")

// interstitialText is the caption of MAL's "we are temporarily restricting
// site connections" page.
const interstitialText = "We are temporarily restricting site connections due to heavy access."

// Loader is the PageLoader over a fetch.Fetcher.
//
// On the interstitial it backs off and tries again. It does not submit the
// interstitial's form: that page is MAL asking automated clients to slow
// down, and the answer is to slow down.
type Loader struct {
	fetcher fetch.Fetcher
	log     logger.Logger
	// Backoff is how long to wait after seeing the interstitial; it doubles
	// each time.
	Backoff time.Duration
	// MaxRestricted is how many interstitials one Load sits out.
	MaxRestricted int
	sleep         func(ctx context.Context, d time.Duration) error
}

func NewLoader(fetcher fetch.Fetcher, log logger.Logger) *Loader {
	return &Loader{fetcher: fetcher, log: log, Backoff: 35 * time.Second, MaxRestricted: 3, sleep: sleepCtx}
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
	backoff := l.Backoff
	for attempt := 0; ; attempt++ {
		page, err := l.fetcher.Fetch(ctx, url, opts)
		if err != nil {
			if errors.Is(err, fetch.ErrNotFound) {
				return nil, crawler.Permanent(err)
			}
			var status *fetch.StatusError
			if errors.As(err, &status) && attempt < l.MaxRestricted {
				wait := backoff
				if status.RetryAfter > wait {
					wait = status.RetryAfter
				}
				l.log.Debug(ctx, "%s; waiting %s before trying again", err, wait)
				if serr := l.sleep(ctx, wait); serr != nil {
					return nil, serr
				}
				backoff *= 2
				continue
			}
			return nil, err
		}
		if !IsRestricted(page) {
			if page.Partial {
				l.log.Warn(ctx, "Page load timed out after %dms, continuing with partial data: %s", opts.LoadTimeoutMs(), url)
			} else {
				l.log.Debug(ctx, "Page loaded successfully: %s", url)
			}
			return page, nil
		}
		if attempt >= l.MaxRestricted {
			return nil, fmt.Errorf("%w: %s", ErrRestricted, url)
		}
		l.log.Debug(ctx, "found MAL's heavy-access page, waiting %s before loading %s again", backoff, url)
		if err := l.sleep(ctx, backoff); err != nil {
			return nil, err
		}
		backoff *= 2
	}
}

// IsRestricted says whether page is MAL's heavy-access interstitial.
func IsRestricted(page *fetch.Page) bool {
	if page == nil || page.Doc == nil {
		return false
	}
	caption := page.Doc.Find(".display-submit .caption").First().Text()
	return strings.Contains(strings.Join(strings.Fields(caption), " "), interstitialText)
}
