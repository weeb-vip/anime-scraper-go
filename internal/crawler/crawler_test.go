package crawler

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
)

type nullSink struct{}

func (nullSink) Publish(progress.Event) {}
func (nullSink) Flush()                 {}

type routeAll struct{ h Handler }

func (r routeAll) Route(progress.Kind, progress.Data) Handler { return r.h }

func newTracker() *progress.Tracker {
	return progress.NewTracker("t", nullSink{}, DefaultRetryLimit+1, nil, nil)
}

func TestCrawlerRunsFollowUpsUntilIdle(t *testing.T) {
	var c *Crawler
	var mu sync.Mutex
	seen := map[string]bool{}
	c = New(routeAll{HandlerFunc(func(ctx context.Context, d progress.Data) error {
		mu.Lock()
		seen[d.URL()] = true
		mu.Unlock()
		if d.URL() == "https://myanimelist.net/anime/1/a" && d.Type() == "" {
			c.Queue(ctx, progress.Data{"url": "https://myanimelist.net/anime/1/a", "type": "episodes", "id": "x"})
		}
		return nil
	})}, newTracker(), Options{Concurrency: 3})
	c.Start(context.Background())
	c.Queue(context.Background(), progress.URLData("https://myanimelist.net/anime/1/a"))
	c.Queue(context.Background(), progress.URLData("https://myanimelist.net/anime/2/b"))
	c.Idle()
	c.Close()
	assert.Len(t, seen, 2, "the episodes follow-up shares its anime URL")
}

func TestCrawlerRetriesAtTheBackOfTheQueue(t *testing.T) {
	var attempts int32
	tr := newTracker()
	c := New(routeAll{HandlerFunc(func(ctx context.Context, d progress.Data) error {
		if atomic.AddInt32(&attempts, 1) < 3 {
			return errors.New("Target closed")
		}
		return nil
	})}, tr, Options{Concurrency: 1})
	c.Start(context.Background())
	c.Queue(context.Background(), progress.URLData("https://myanimelist.net/anime/1/a"))
	c.Idle()
	c.Close()
	assert.EqualValues(t, 3, attempts)
	assert.Equal(t, 1, tr.Counts().OK)
}

func TestCrawlerGivesUpAfterTheRetryLimit(t *testing.T) {
	var attempts int32
	tr := newTracker()
	c := New(routeAll{HandlerFunc(func(context.Context, progress.Data) error {
		atomic.AddInt32(&attempts, 1)
		return errors.New("boom")
	})}, tr, Options{Concurrency: 2, RetryLimit: 3})
	c.Start(context.Background())
	c.Queue(context.Background(), progress.URLData("https://myanimelist.net/anime/1/a"))
	c.Idle()
	c.Close()
	assert.EqualValues(t, 4, attempts)
	assert.Equal(t, 1, tr.Counts().Failed)
}

func TestCrawlerDoesNotRetryPermanentErrors(t *testing.T) {
	var attempts int32
	c := New(routeAll{HandlerFunc(func(context.Context, progress.Data) error {
		atomic.AddInt32(&attempts, 1)
		return Permanent(errors.New("page not found (404)"))
	})}, newTracker(), Options{Concurrency: 1})
	c.Start(context.Background())
	c.Queue(context.Background(), progress.URLData("https://myanimelist.net/anime/1/a"))
	c.Idle()
	c.Close()
	assert.EqualValues(t, 1, attempts)
}

func TestCrawlerTimesOutAndRecoversPanics(t *testing.T) {
	tr := newTracker()
	c := New(routeAll{HandlerFunc(func(ctx context.Context, d progress.Data) error {
		if d.URL() == "https://myanimelist.net/anime/1/slow" {
			<-ctx.Done()
			return ctx.Err()
		}
		panic("nil map")
	})}, tr, Options{Concurrency: 2, RetryLimit: -1, Timeout: 20 * time.Millisecond})
	c.Start(context.Background())
	c.Queue(context.Background(), progress.URLData("https://myanimelist.net/anime/1/slow"))
	c.Queue(context.Background(), progress.URLData("https://myanimelist.net/anime/2/panics"))
	c.Idle()
	c.Close()
	require.Equal(t, 2, tr.Counts().Failed)
}
