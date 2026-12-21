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

func TestFatalStopsTheRunAndDropsWhatIsQueued(t *testing.T) {
	tr := newTracker()
	var calls atomic.Int32
	c := New(routeAll{HandlerFunc(func(ctx context.Context, d progress.Data) error {
		calls.Add(1)
		if d.URL() == "https://myanimelist.net/anime/3/c" {
			return Fatal(errors.New("site is refusing us"))
		}
		return nil
	})}, tr, Options{Concurrency: 1})
	for _, u := range []string{"1/a", "2/b", "3/c", "4/d", "5/e"} {
		c.Queue(context.Background(), progress.URLData("https://myanimelist.net/anime/"+u))
	}
	c.Start(context.Background())
	c.Idle()
	defer c.Close()

	require.EqualError(t, c.Err(), "site is refusing us")
	assert.EqualValues(t, 3, calls.Load(), "nothing after the fatal item runs")
	counts := tr.Counts()
	assert.Equal(t, 5, counts.Known)
	assert.Equal(t, 2, counts.OK)
	assert.Equal(t, 3, counts.Failed, "the fatal item and the two dropped ones; none retried")

	c.Queue(context.Background(), progress.URLData("https://myanimelist.net/anime/6/f"))
	assert.Equal(t, 5, tr.Counts().Known, "a stopped run takes nothing new")
}

func TestErrIsNilForARunThatFinishes(t *testing.T) {
	c := New(routeAll{HandlerFunc(func(context.Context, progress.Data) error { return nil })}, newTracker(), Options{Concurrency: 2})
	c.Queue(context.Background(), progress.URLData("https://myanimelist.net/anime/1/a"))
	c.Start(context.Background())
	c.Idle()
	c.Close()
	assert.NoError(t, c.Err())
}

func TestGateRunsBeforeEachItemOutsideItsTimeout(t *testing.T) {
	// A pause longer than the item timeout: the item must not time out
	// waiting for it, because the wait happens at the gate.
	tr := newTracker()
	var gated atomic.Int32
	c := New(routeAll{HandlerFunc(func(ctx context.Context, d progress.Data) error {
		return nil
	})}, tr, Options{Concurrency: 1, RetryLimit: -1, Timeout: 20 * time.Millisecond, Gate: func(ctx context.Context) error {
		gated.Add(1)
		time.Sleep(60 * time.Millisecond)
		return nil
	}})
	c.Start(context.Background())
	c.Queue(context.Background(), progress.URLData("https://myanimelist.net/anime/1/a"))
	c.Queue(context.Background(), progress.URLData("https://myanimelist.net/anime/2/b"))
	c.Idle()
	c.Close()
	assert.Equal(t, int32(2), gated.Load())
	counts := tr.Counts()
	assert.Equal(t, 2, counts.OK, "neither item timed out at the gate")
	assert.Equal(t, 0, counts.Failed)
}
