package myanimelist

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
)

const restrictedHTML = `<html><body><div class="display-submit"><p class="caption">We are temporarily restricting site connections due to heavy access.
        Please click "Submit" to verify that you are not a bot.</p><button type="submit">Submit</button></div></body></html>`

type response func() (*fetch.Page, error)

// scriptedFetcher returns its responses in order, then repeats the last.
type scriptedFetcher struct {
	mu        sync.Mutex
	responses []response
	calls     int
}

func (s *scriptedFetcher) Fetch(context.Context, string, fetch.Options) (*fetch.Page, error) {
	s.mu.Lock()
	i := s.calls
	if i >= len(s.responses) {
		i = len(s.responses) - 1
	}
	s.calls++
	r := s.responses[i]
	s.mu.Unlock()
	return r()
}
func (s *scriptedFetcher) Close() error { return nil }

func htmlPage(body string, partial bool) response {
	return func() (*fetch.Page, error) {
		doc, err := goquery.NewDocumentFromReader(strings.NewReader(body))
		return &fetch.Page{Doc: doc, Partial: partial, Status: 200}, err
	}
}

func httpStatus(code int, retryAfter time.Duration) response {
	return func() (*fetch.Page, error) {
		return nil, &fetch.StatusError{Status: code, URL: "u", RetryAfter: retryAfter}
	}
}

var okPage = htmlPage(`<html><body><h1>ok</h1></body></html>`, false)

// testLoader has a fake clock: sleeping moves it forward.
type testLoader struct {
	*Loader
	mu    sync.Mutex
	clock time.Time
	slept []time.Duration
	logs  *bytes.Buffer
}

func newTestLoader(f fetch.Fetcher) *testLoader {
	tl := &testLoader{clock: time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC), logs: &bytes.Buffer{}}
	tl.Loader = NewLoader(f, logger.New(logger.LevelDebug, tl.logs))
	tl.Loader.now = func() time.Time { tl.mu.Lock(); defer tl.mu.Unlock(); return tl.clock }
	tl.Loader.sleep = func(_ context.Context, d time.Duration) error {
		tl.mu.Lock()
		defer tl.mu.Unlock()
		tl.slept = append(tl.slept, d)
		tl.clock = tl.clock.Add(d)
		return nil
	}
	return tl
}

func TestLoaderBacksOffFromTheHeavyAccessPageWithoutSubmittingIt(t *testing.T) {
	f := &scriptedFetcher{responses: []response{htmlPage(restrictedHTML, false), okPage}}
	l := newTestLoader(f)
	page, err := l.Load(context.Background(), "https://myanimelist.net/anime/1", fetch.Options{})
	require.NoError(t, err)
	assert.Equal(t, "ok", page.Doc.Find("h1").Text())
	assert.Equal(t, []time.Duration{35 * time.Second}, l.slept)
	assert.Equal(t, 2, f.calls, "loaded again, never submitted")
	assert.Contains(t, l.logs.String(), "every worker pauses for 35s")
}

// wafChallenge is MAL's AWS WAF challenge as the HTTP fetcher returns it: a
// 202 page with no title, only the challenge script.
func wafChallenge(status int) response {
	return func() (*fetch.Page, error) {
		body, err := os.ReadFile("parse/testdata/aws-waf-challenge.html")
		if err != nil {
			return nil, err
		}
		doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
		return &fetch.Page{Doc: doc, Status: status}, err
	}
}

func TestLoaderBacksOffFromTheWAFChallengeWithoutRunningIt(t *testing.T) {
	// The block the first Go character backfill looped on: 202 and a
	// challenge page, read as an empty manga page 7,000 times.
	for name, challenge := range map[string]response{
		"challenge page, HTTP 202":           wafChallenge(202),
		"challenge page, status unknown (0)": wafChallenge(0),
		"any page, HTTP 202": func() (*fetch.Page, error) {
			p, err := htmlPage("<html><body></body></html>", false)()
			p.Status = 202
			return p, err
		},
	} {
		f := &scriptedFetcher{responses: []response{challenge, okPage}}
		l := newTestLoader(f)
		page, err := l.Load(context.Background(), "https://myanimelist.net/manga/1895", fetch.Options{})
		require.NoError(t, err, name)
		assert.Equal(t, "ok", page.Doc.Find("h1").Text(), name)
		assert.Equal(t, []time.Duration{35 * time.Second}, l.slept, name)
		assert.Contains(t, l.logs.String(), "(the AWS WAF challenge); every worker pauses for 35s", name)
	}
}

func TestLoaderStopsTheRunWhenTheWAFChallengeStays(t *testing.T) {
	f := &scriptedFetcher{responses: []response{wafChallenge(202)}}
	l := newTestLoader(f)
	var err error
	for i := 0; i < 3 && !isFatalErr(err); i++ {
		_, err = l.Load(context.Background(), "https://myanimelist.net/manga/1895", fetch.Options{})
		require.ErrorIs(t, err, ErrRestricted)
	}
	assert.True(t, isFatalErr(err), "6 refusals in a row stop the run: %v", err)
	assert.Equal(t, 7, f.calls, "the 7th refusal stops it; nothing is fetched after")
	assert.Equal(t, []time.Duration{35 * time.Second, 70 * time.Second, 140 * time.Second, 280 * time.Second, 560 * time.Second, 1120 * time.Second}, l.slept)
}

func TestRestrictionLeavesRealPagesAlone(t *testing.T) {
	for _, fixture := range []string{"manga-2-berserk.html", "anime-5114-fmab.html", "character_11_edward_elric.html"} {
		body, err := os.ReadFile("parse/testdata/" + fixture)
		require.NoError(t, err)
		doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
		require.NoError(t, err)
		assert.Empty(t, Restriction(&fetch.Page{Doc: doc, Status: 200}), fixture)
	}
}

func TestLoaderTreatsErrorStatusesAsRefusals(t *testing.T) {
	// The block that looped the first Go manga run: MAL answered 405 to
	// everything, and the page was read as an empty one.
	for _, code := range []int{403, 405, 429, 503} {
		f := &scriptedFetcher{responses: []response{httpStatus(code, 0), okPage}}
		l := newTestLoader(f)
		_, err := l.Load(context.Background(), "u", fetch.Options{})
		require.NoError(t, err, code)
		assert.Equal(t, []time.Duration{35 * time.Second}, l.slept, code)
	}
}

func TestLoaderGivesTheItemBackAfterThreeRefusals(t *testing.T) {
	f := &scriptedFetcher{responses: []response{htmlPage(restrictedHTML, false)}}
	l := newTestLoader(f)
	_, err := l.Load(context.Background(), "https://myanimelist.net/anime/1", fetch.Options{})
	assert.ErrorIs(t, err, ErrRestricted)
	assert.Equal(t, 3, f.calls)
	assert.Equal(t, []time.Duration{35 * time.Second, 70 * time.Second}, l.slept, "doubling; the third refusal returns at once")
	assert.Equal(t, 3, l.blocked, "refusals in a row carry over to the next item")
}

func TestLoaderStopsTheRunAfterTooManyRefusalsInARow(t *testing.T) {
	f := &scriptedFetcher{responses: []response{httpStatus(405, 0)}}
	l := newTestLoader(f)
	var err error
	for i := 0; i < 5 && err == nil || errors.Is(err, ErrRestricted) && !isFatalErr(err); i++ {
		_, err = l.Load(context.Background(), fmt.Sprintf("u%d", i), fetch.Options{})
	}
	require.True(t, isFatalErr(err), "the run stops: %v", err)
	assert.ErrorIs(t, err, ErrRestricted)
	assert.Equal(t, 7, f.calls, "six pauses, then the seventh refusal stops it")
	assert.Equal(t, []time.Duration{35 * time.Second, 70 * time.Second, 140 * time.Second, 280 * time.Second, 560 * time.Second, 1120 * time.Second}, l.slept)
	assert.Contains(t, l.logs.String(), "7 refusals in a row, the last HTTP 405")

	// Once stopped, nothing else is fetched.
	_, err = l.Load(context.Background(), "next", fetch.Options{})
	assert.True(t, isFatalErr(err))
	assert.Equal(t, 7, f.calls)
}

func TestLoaderASuccessResetsTheRunOfRefusals(t *testing.T) {
	f := &scriptedFetcher{responses: []response{httpStatus(429, 0), okPage, httpStatus(429, 0), okPage}}
	l := newTestLoader(f)
	for i := 0; i < 2; i++ {
		_, err := l.Load(context.Background(), "u", fetch.Options{})
		require.NoError(t, err)
	}
	assert.Equal(t, []time.Duration{35 * time.Second, 35 * time.Second}, l.slept, "the second refusal starts over at 35s")
}

func TestLoaderPauseIsSharedByEveryWorker(t *testing.T) {
	f := &scriptedFetcher{}
	l := newTestLoader(f)
	// Worker A's request is refused while it is in flight, another worker
	// starts a 20s pause: A's refusal neither counts nor lengthens the pause,
	// and A waits it out before loading again.
	f.responses = []response{
		func() (*fetch.Page, error) {
			l.Loader.mu.Lock()
			l.Loader.pausedUntil = l.clock.Add(20 * time.Second)
			l.Loader.blocked = 1
			l.Loader.mu.Unlock()
			return nil, &fetch.StatusError{Status: 405, URL: "a"}
		},
		okPage,
	}
	_, err := l.Load(context.Background(), "a", fetch.Options{})
	require.NoError(t, err)
	assert.Equal(t, []time.Duration{20 * time.Second}, l.slept)
	assert.Equal(t, 2, f.calls)

	// And a worker starting a load during a pause waits before fetching.
	l.Loader.pausedUntil = l.clock.Add(15 * time.Second)
	l.slept = nil
	_, err = l.Load(context.Background(), "b", fetch.Options{})
	require.NoError(t, err)
	assert.Equal(t, []time.Duration{15 * time.Second}, l.slept)
	assert.Equal(t, 3, f.calls, "one fetch, after the pause")
}

func TestLoaderRetryAfterWinsWhenLonger(t *testing.T) {
	f := &scriptedFetcher{responses: []response{httpStatus(429, 2*time.Minute), okPage}}
	l := newTestLoader(f)
	_, err := l.Load(context.Background(), "u", fetch.Options{})
	require.NoError(t, err)
	assert.Equal(t, []time.Duration{2 * time.Minute}, l.slept)
}

func TestLoaderNotFoundIsPermanent(t *testing.T) {
	f := &scriptedFetcher{responses: []response{func() (*fetch.Page, error) { return nil, fmt.Errorf("%w: u", fetch.ErrNotFound) }}}
	l := newTestLoader(f)
	_, err := l.Load(context.Background(), "u", fetch.Options{})
	require.Error(t, err)
	assert.ErrorIs(t, err, fetch.ErrNotFound)
	assert.Empty(t, l.slept)
}

func TestLoaderPartialLoadWarnsAgainstTheItem(t *testing.T) {
	f := &scriptedFetcher{responses: []response{htmlPage(`<p>half</p>`, true)}}
	l := newTestLoader(f)
	scope := &progress.ItemScope{ID: "anime:1", Attempt: 1}
	page, err := l.Load(progress.WithScope(context.Background(), scope), "https://myanimelist.net/anime/1", fetch.Options{})
	require.NoError(t, err)
	assert.True(t, page.Partial)
	require.Len(t, scope.Warnings(), 1)
	assert.Contains(t, scope.Warnings()[0], "Page load timed out after 15000ms, continuing with partial data")
	assert.Contains(t, l.logs.String(), "WARN [ScraperCommandModule] [item:anime:1]")
}

func TestLoaderRefusalIsNotAWarningOnTheItem(t *testing.T) {
	f := &scriptedFetcher{responses: []response{httpStatus(405, 0), okPage}}
	l := newTestLoader(f)
	scope := &progress.ItemScope{ID: "anime:1", Attempt: 1}
	_, err := l.Load(progress.WithScope(context.Background(), scope), "u", fetch.Options{})
	require.NoError(t, err)
	assert.Empty(t, scope.Warnings(), "a page that loads after a pause is a clean load")
}

func isFatalErr(err error) bool {
	// crawler.Fatal's type is unexported; its message is the stop message.
	return err != nil && strings.Contains(err.Error(), "stopping the run")
}

// optsFetcher records the options each load reached the fetcher with.
type optsFetcher struct{ opts []fetch.Options }

func (f *optsFetcher) Fetch(_ context.Context, _ string, o fetch.Options) (*fetch.Page, error) {
	f.opts = append(f.opts, o)
	return okPage()
}
func (f *optsFetcher) Close() error { return nil }

func TestLoaderLoadsMALPagesAsHTMLOnly(t *testing.T) {
	f := &optsFetcher{}
	l := newTestLoader(f)
	_, err := l.Load(context.Background(), "https://myanimelist.net/character/11", fetch.Options{})
	require.NoError(t, err)
	_, err = l.Load(context.Background(), "https://myanimelist.net/anime/1", fetch.Options{Render: fetch.RenderFull})
	require.NoError(t, err)
	assert.Equal(t, fetch.RenderHTML, f.opts[0].Render, "MAL's profile fills in an unset render")
	assert.Equal(t, fetch.RenderFull, f.opts[1].Render, "a load that asks for a full render gets one")
}

func TestLoaderWaitsOutABlockWithoutStoppingTheRun(t *testing.T) {
	// FETCH_WAIT_OUT_BLOCKS: MAL refuses 12 times in a row, then lets us in.
	// The run never stops; pauses double to MaxPause and stay there.
	responses := make([]response, 0, 13)
	for i := 0; i < 12; i++ {
		responses = append(responses, wafChallenge(202))
	}
	f := &scriptedFetcher{responses: append(responses, okPage)}
	l := newTestLoader(f)
	l.MaxBlocked = 0
	l.MaxPause = 10 * time.Minute

	var page *fetch.Page
	var err error
	for i := 0; i < 13; i++ {
		require.NoError(t, l.WaitForPause(context.Background()), "the gate never stops the run")
		page, err = l.Load(context.Background(), fmt.Sprintf("u%d", i), fetch.Options{})
		if err == nil {
			break
		}
		require.ErrorIs(t, err, ErrRestricted, "a refused page goes back to the queue")
		assert.False(t, isFatalErr(err), "refusal %d must not stop the run", i+1)
	}
	require.NoError(t, err)
	assert.Equal(t, "ok", page.Doc.Find("h1").Text())
	assert.Equal(t, 13, f.calls, "one fetch per refusal: the page is given back, not retried inside the item")
	assert.Equal(t, []time.Duration{
		35 * time.Second, 70 * time.Second, 140 * time.Second, 280 * time.Second, 560 * time.Second,
		10 * time.Minute, 10 * time.Minute, 10 * time.Minute, 10 * time.Minute, 10 * time.Minute, 10 * time.Minute, 10 * time.Minute,
	}, l.slept)
	assert.Contains(t, l.logs.String(), "refusal 12 in a row; the run waits it out")
}

func TestLoaderPauseIsCappedByDefault(t *testing.T) {
	l := newTestLoader(&scriptedFetcher{responses: []response{okPage}})
	assert.Equal(t, 30*time.Minute, l.MaxPause)
	assert.Equal(t, 35*time.Second, l.pause(1))
	assert.Equal(t, 1120*time.Second, l.pause(6), "the default stop-after-6 schedule is unchanged")
	assert.Equal(t, 30*time.Minute, l.pause(7))
	assert.Equal(t, 30*time.Minute, l.pause(200), "no overflow on a long block")
}
