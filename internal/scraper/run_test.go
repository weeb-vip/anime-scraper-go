package scraper

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/config"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

func TestStartLoadsTheTagSeedAndCarriesOnWhenItFails(t *testing.T) {
	var logs bytes.Buffer
	seeded := 0
	noFetcher := errors.New("no fetcher")
	f := NewRunFactory(config.ProgressConfig{}, Services{
		SeedTags: func(context.Context) error { seeded++; return errors.New("bad seed") },
	}, func(RunOptions) (fetch.Fetcher, error) { return nil, noFetcher }, logger.New(logger.LevelDebug, &logs))

	_, err := f.Start(context.Background(), RunOptions{})
	assert.ErrorIs(t, err, noFetcher, "the run went on past the seed")
	assert.Equal(t, 1, seeded)
	assert.Contains(t, logs.String(), "bad seed")
}

type nopTagger struct{}

func (nopTagger) SetSourceTags(context.Context, taxonomy.MediaKind, string, string, []taxonomy.SourceTag) error {
	return nil
}

type nopFetcher struct{}

func (nopFetcher) Fetch(context.Context, string, fetch.Options) (*fetch.Page, error) { return nil, nil }
func (nopFetcher) Close() error                                                      { return nil }

func TestARunWithoutTheTagTablesRecordsNoTags(t *testing.T) {
	var logs bytes.Buffer
	f := NewRunFactory(config.ProgressConfig{}, Services{
		Tags:     nopTagger{},
		SeedTags: func(context.Context) error { return errors.New(`relation "tag" does not exist`) },
	}, func(RunOptions) (fetch.Fetcher, error) { return nopFetcher{}, nil }, logger.New(logger.LevelDebug, &logs))
	f.NewSink = func() progress.Sink { return progress.NullSink{} }

	run, err := f.Start(context.Background(), RunOptions{})
	assert.NoError(t, err)
	defer run.Close()
	assert.Nil(t, run.tags, "tagging is off for the run, so pages don't each warn")
	assert.Contains(t, logs.String(), "this run records no tags")
}

func TestARunWithTheTagTablesRecordsTags(t *testing.T) {
	f := NewRunFactory(config.ProgressConfig{}, Services{
		Tags:     nopTagger{},
		SeedTags: func(context.Context) error { return nil },
	}, func(RunOptions) (fetch.Fetcher, error) { return nopFetcher{}, nil }, logger.New(logger.LevelDebug, &bytes.Buffer{}))
	f.NewSink = func() progress.Sink { return progress.NullSink{} }

	run, err := f.Start(context.Background(), RunOptions{})
	assert.NoError(t, err)
	defer run.Close()
	assert.NotNil(t, run.tags)
}

func TestFetcherFactoryModes(t *testing.T) {
	for mode, want := range map[string]any{"": &fetch.AutoFetcher{}, "auto": &fetch.AutoFetcher{}, "HTTP": &fetch.HTTPFetcher{}} {
		var cfg config.Config
		cfg.FetchConfig.Mode = mode
		// FETCH_RPS 0 leaves the fetcher unwrapped, so its type shows.
		f, err := NewFetcherFactory(cfg)(RunOptions{})
		require.NoError(t, err, mode)
		assert.IsType(t, want, f, mode)
		require.NoError(t, f.Close())
	}
	var cfg config.Config
	cfg.FetchConfig.Mode = "chrome"
	_, err := NewFetcherFactory(cfg)(RunOptions{})
	assert.ErrorContains(t, err, "want auto, browser or http")
}
