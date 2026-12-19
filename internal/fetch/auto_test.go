package fetch

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingFetcher struct {
	name   string
	urls   []string
	closed bool
}

func (f *recordingFetcher) Fetch(_ context.Context, url string, _ Options) (*Page, error) {
	f.urls = append(f.urls, url)
	return &Page{URL: url}, nil
}

func (f *recordingFetcher) Close() error { f.closed = true; return nil }

func TestAutoFetcherServesHTMLPagesWithoutABrowser(t *testing.T) {
	html := &recordingFetcher{}
	started := 0
	f := NewAutoFetcher(html, func() (Fetcher, error) { started++; return &recordingFetcher{}, nil })

	for _, u := range []string{"a", "b"} {
		_, err := f.Fetch(context.Background(), u, Options{Render: RenderHTML})
		require.NoError(t, err)
	}
	assert.Equal(t, []string{"a", "b"}, html.urls)
	assert.Zero(t, started, "no page needed a browser, so none was started")
	require.NoError(t, f.Close())
	assert.True(t, html.closed)
}

func TestAutoFetcherStartsTheBrowserOnceForPagesThatNeedIt(t *testing.T) {
	html, browser := &recordingFetcher{}, &recordingFetcher{}
	started := 0
	f := NewAutoFetcher(html, func() (Fetcher, error) { started++; return browser, nil })

	for _, o := range []Options{{Render: RenderFull}, {}, {Render: RenderHTML}, {Render: RenderFull}} {
		_, err := f.Fetch(context.Background(), o.Render.String(), o)
		require.NoError(t, err)
	}
	assert.Equal(t, 1, started)
	assert.Equal(t, []string{"full", "unset", "full"}, browser.urls, "an unset render is a full one")
	assert.Equal(t, []string{"html"}, html.urls)
	require.NoError(t, f.Close())
	assert.True(t, browser.closed)
}

func TestAutoFetcherRetriesAFailedBrowserStart(t *testing.T) {
	calls := 0
	f := NewAutoFetcher(&recordingFetcher{}, func() (Fetcher, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("no chromium")
		}
		return &recordingFetcher{}, nil
	})
	_, err := f.Fetch(context.Background(), "u", Options{Render: RenderFull})
	require.Error(t, err)
	_, err = f.Fetch(context.Background(), "u", Options{Render: RenderFull})
	require.NoError(t, err)
}
