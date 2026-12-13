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

	opts, err = syncFlags{kind: "manga", year: 2027}.options(now)
	require.NoError(t, err)
	assert.Equal(t, 2027, opts.Query.Year)
	assert.Equal(t, "work starting in 2027", describeSync(syncFlags{year: 2027}, opts))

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
		"year and season": {kind: "anime", year: 2027, season: "WINTER_2027"},
		"year too early":  {kind: "anime", year: 1899},
		"year too late":   {kind: "anime", year: 2030},
	} {
		_, err := f.options(now)
		assert.Error(t, err, name)
	}
}

func TestSyncCommandRejectsBadFlagsBeforeConnecting(t *testing.T) {
	_, _, code := run(t, "sync", "anilist")
	assert.Equal(t, 1, code)
}

func TestMangaSyncFlags(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)

	opts, err := mangaSyncFlags{updatedSince: "2018-01-01", limit: 3, dryRun: true}.mangaDexOptions(now)
	require.NoError(t, err)
	assert.Equal(t, taxonomy.MediaWork, opts.Query.Kind)
	assert.Equal(t, time.Date(2018, 1, 1, 0, 0, 0, 0, time.UTC), *opts.Query.UpdatedSince)
	assert.Equal(t, 3, opts.Query.Limit)
	assert.True(t, opts.DryRun)

	opts, err = mangaSyncFlags{ids: "801513BA-A712-498C-8F57-CAE55B38CC92"}.mangaDexOptions(now)
	require.NoError(t, err)
	assert.Equal(t, []string{"801513ba-a712-498c-8f57-cae55b38cc92"}, opts.IDs)

	for name, f := range map[string]mangaSyncFlags{
		"neither":        {},
		"both":           {ids: "801513ba-a712-498c-8f57-cae55b38cc92", updatedSince: "7d"},
		"bad id":         {ids: "2"},
		"bad since":      {updatedSince: "soon"},
		"negative limit": {updatedSince: "7d", limit: -1},
	} {
		_, err := f.mangaDexOptions(now)
		assert.Error(t, err, name)
	}

	opts, err = mangaSyncFlags{}.mangaUpdatesOptions()
	require.NoError(t, err)
	assert.Empty(t, opts.IDs, "no ids: the crosswalked works")
	assert.Equal(t, taxonomy.MediaWork, opts.Query.Kind)

	opts, err = mangaSyncFlags{ids: "pb8uwds, 19001585632,https://www.mangaupdates.com/series/8q91xb4/x", limit: 2}.mangaUpdatesOptions()
	require.NoError(t, err)
	assert.Equal(t, []string{"55099564912", "19001585632", "19001585632"}, opts.IDs)
	assert.Equal(t, 2, opts.Query.Limit)

	// Slugs whose decimal ids are 7 digits and 5 digits: the canonical ids
	// are handed on as they are (the source fetches them without parsing
	// again, see mangaupdates.TestSourceFetchAndDiscover).
	opts, err = mangaSyncFlags{ids: "qglj,abc"}.mangaUpdatesOptions()
	require.NoError(t, err)
	assert.Equal(t, []string{"1234567", "13368"}, opts.IDs)

	_, err = mangaSyncFlags{ids: "33"}.mangaUpdatesOptions()
	assert.ErrorContains(t, err, "legacy")
	_, err = mangaSyncFlags{ids: " , "}.mangaUpdatesOptions()
	assert.Error(t, err)
	_, err = mangaSyncFlags{limit: -1}.mangaUpdatesOptions()
	assert.Error(t, err)
	_, err = mangaSyncFlags{maxRead: -1}.mangaUpdatesOptions()
	assert.Error(t, err)
	opts, err = mangaSyncFlags{limit: 3, maxRead: 500}.mangaUpdatesOptions()
	require.NoError(t, err)
	assert.Equal(t, 500, opts.MaxRead)
}

func TestMangaSyncCommandsRejectBadFlagsBeforeConnecting(t *testing.T) {
	_, _, code := run(t, "sync", "mangadex")
	assert.Equal(t, 1, code)
	_, _, code = run(t, "sync", "mangaupdates", "--ids", "33")
	assert.Equal(t, 1, code)
}
