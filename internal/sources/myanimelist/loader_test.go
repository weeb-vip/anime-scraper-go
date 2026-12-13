package myanimelist

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/crawler"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
)

const restrictedHTML = `<html><body><div class="display-submit"><p class="caption">We are temporarily restricting site connections due to heavy access.
        Please click "Submit" to verify that you are not a bot.</p><button type="submit">Submit</button></div></body></html>`

// scriptedFetcher returns its responses in order.
type scriptedFetcher struct {
	responses []func() (*fetch.Page, error)
	calls     int
}

func (s *scriptedFetcher) Fetch(_ context.Context, url string, _ fetch.Options) (*fetch.Page, error) {
	r := s.responses[s.calls]
	s.calls++
	return r()
}
func (s *scriptedFetcher) Close() error { return nil }

func htmlPage(body string, partial bool) func() (*fetch.Page, error) {
	return func() (*fetch.Page, error) {
		doc, err := goquery.NewDocumentFromReader(strings.NewReader(body))
		return &fetch.Page{Doc: doc, Partial: partial}, err
	}
}

func newTestLoader(f fetch.Fetcher, logs *bytes.Buffer) (*Loader, *[]time.Duration) {
	l := NewLoader(f, logger.New(logger.LevelDebug, logs))
	var slept []time.Duration
	l.sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }
	return l, &slept
}

func TestLoaderBacksOffFromTheHeavyAccessPageWithoutSubmittingIt(t *testing.T) {
	var logs bytes.Buffer
	f := &scriptedFetcher{responses: []func() (*fetch.Page, error){
		htmlPage(restrictedHTML, false),
		htmlPage(`<html><body><h1>ok</h1></body></html>`, false),
	}}
	l, slept := newTestLoader(f, &logs)
	page, err := l.Load(context.Background(), "https://myanimelist.net/anime/1", fetch.Options{})
	require.NoError(t, err)
	assert.Equal(t, "ok", page.Doc.Find("h1").Text())
	assert.Equal(t, []time.Duration{35 * time.Second}, *slept)
	assert.Equal(t, 2, f.calls, "loaded again, never submitted")
}

func TestLoaderGivesUpAfterRepeatedRestriction(t *testing.T) {
	var logs bytes.Buffer
	f := &scriptedFetcher{}
	for i := 0; i < 4; i++ {
		f.responses = append(f.responses, htmlPage(restrictedHTML, false))
	}
	l, slept := newTestLoader(f, &logs)
	_, err := l.Load(context.Background(), "https://myanimelist.net/anime/1", fetch.Options{})
	assert.ErrorIs(t, err, ErrRestricted)
	assert.Equal(t, []time.Duration{35 * time.Second, 70 * time.Second, 140 * time.Second}, *slept, "doubling backoff")
}

func TestLoaderRetryAfterAndNotFound(t *testing.T) {
	var logs bytes.Buffer
	f := &scriptedFetcher{responses: []func() (*fetch.Page, error){
		func() (*fetch.Page, error) {
			return nil, &fetch.StatusError{Status: 429, RetryAfter: 2 * time.Minute}
		},
		htmlPage(`<p>ok</p>`, false),
	}}
	l, slept := newTestLoader(f, &logs)
	_, err := l.Load(context.Background(), "u", fetch.Options{})
	require.NoError(t, err)
	assert.Equal(t, []time.Duration{2 * time.Minute}, *slept, "Retry-After wins when longer")

	f = &scriptedFetcher{responses: []func() (*fetch.Page, error){
		func() (*fetch.Page, error) { return nil, fmt.Errorf("%w: u", fetch.ErrNotFound) },
	}}
	l, _ = newTestLoader(f, &logs)
	_, err = l.Load(context.Background(), "u", fetch.Options{})
	require.Error(t, err)
	assert.True(t, errors.Is(err, fetch.ErrNotFound))
	var p interface{ Unwrap() error }
	assert.True(t, errors.As(err, &p))
	_ = crawler.Permanent // a 404 is wrapped Permanent so the crawler does not retry it
}

func TestLoaderPartialLoadWarnsAgainstTheItem(t *testing.T) {
	var logs bytes.Buffer
	f := &scriptedFetcher{responses: []func() (*fetch.Page, error){htmlPage(`<p>half</p>`, true)}}
	l, _ := newTestLoader(f, &logs)
	scope := &progress.ItemScope{ID: "anime:1", Attempt: 1}
	page, err := l.Load(progress.WithScope(context.Background(), scope), "https://myanimelist.net/anime/1", fetch.Options{})
	require.NoError(t, err)
	assert.True(t, page.Partial)
	require.Len(t, scope.Warnings(), 1)
	assert.Contains(t, scope.Warnings()[0], "Page load timed out after 15000ms, continuing with partial data")
	assert.Contains(t, logs.String(), "WARN [ScraperCommandModule] [item:anime:1]")
}
