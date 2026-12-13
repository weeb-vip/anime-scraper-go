package scraper

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/weeb-vip/anime-scraper-go/config"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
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
