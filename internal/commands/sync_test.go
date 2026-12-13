package commands

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

func TestSyncFlags(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)

	opts, err := syncFlags{kind: "anime", season: "winter_2027", limit: 10}.options(now)
	require.NoError(t, err)
	assert.Equal(t, taxonomy.MediaAnime, opts.Query.Kind)
	assert.Equal(t, "WINTER_2027", opts.Query.Season)
	assert.Equal(t, 10, opts.Query.Limit)

	opts, err = syncFlags{kind: "manga", ids: "30002, 30013", dryRun: true}.options(now)
	require.NoError(t, err)
	assert.Equal(t, taxonomy.MediaWork, opts.Query.Kind)
	assert.Equal(t, []string{"30002", "30013"}, opts.IDs)
	assert.True(t, opts.DryRun)

	opts, err = syncFlags{kind: "anime", updatedSince: "7d"}.options(now)
	require.NoError(t, err)
	assert.Equal(t, now.AddDate(0, 0, -7), *opts.Query.UpdatedSince)

	opts, err = syncFlags{kind: "anime", updatedSince: "12h"}.options(now)
	require.NoError(t, err)
	assert.Equal(t, now.Add(-12*time.Hour), *opts.Query.UpdatedSince)

	opts, err = syncFlags{kind: "anime", updatedSince: "2026-12-01"}.options(now)
	require.NoError(t, err)
	assert.Equal(t, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), *opts.Query.UpdatedSince)

	opts, err = syncFlags{kind: "manga", all: true}.options(now)
	require.NoError(t, err)
	assert.True(t, opts.Query.All)
	assert.Equal(t, taxonomy.MediaWork, opts.Query.Kind)
	assert.Equal(t, "every work (by start date)", describeSync(syncFlags{all: true}, opts))

	opts, err = syncFlags{kind: "anime", fromCatalog: true, includeMatched: true}.options(now)
	require.NoError(t, err)
	assert.False(t, opts.Query.All)
	assert.Nil(t, opts.Query.UpdatedSince)
	opts.Query.MalIDs = []int{1, 5}
	assert.Equal(t, "anime of ours by MAL id (2 ids, matched or not)", describeSync(syncFlags{fromCatalog: true, includeMatched: true}, opts))

	for name, f := range map[string]syncFlags{
		"no selector":     {kind: "anime"},
		"two selectors":   {kind: "anime", season: "WINTER_2027", ids: "1"},
		"bad kind":        {kind: "novel", ids: "1"},
		"bad id":          {kind: "anime", ids: "1,x"},
		"bad season":      {kind: "anime", season: "2027"},
		"manga season":    {kind: "manga", season: "WINTER_2027"},
		"bad since":       {kind: "anime", updatedSince: "soon"},
		"negative limit":  {kind: "anime", ids: "1", limit: -1},
		"all and since":   {kind: "anime", all: true, updatedSince: "7d"},
		"all and catalog": {kind: "anime", all: true, fromCatalog: true},
		"stray include":   {kind: "anime", all: true, includeMatched: true},
	} {
		_, err := f.options(now)
		assert.Error(t, err, name)
	}
}

func TestSyncCommandRejectsBadFlagsBeforeConnecting(t *testing.T) {
	_, _, code := run(t, "sync", "anilist")
	assert.Equal(t, 1, code)
}
