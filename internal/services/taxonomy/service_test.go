package taxonomy

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/media_source_tag"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/tag"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/tag_alias"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/unmapped_tag"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy/seed"
)

func ptr[T any](v T) *T { return &v }

var ctx = context.Background()

const mediaID = "6b0d4b9e-1f6e-4a5e-9a59-6d3f3f0d7c11"

func TestSourceRowsMergesDefaultsAndSorts(t *testing.T) {
	rows, err := sourceRows(taxonomy.MediaAnime, mediaID, taxonomy.SourceAniList, []taxonomy.SourceTag{
		{Key: "tag:5", Name: "Tragedy", Rank: ptr(40)},
		{Name: "  Slice   of Life "},
		{Key: "tag:5", Name: "Tragedy again", Rank: ptr(70), Spoiler: true},
		{Key: "tag:5", Rank: ptr(10)},
		{Source: taxonomy.SourceAniList, Key: "tag:9", Rank: ptr(250)},
		{Key: "tag:1", Rank: ptr(-3)},
		{}, // nothing to key it by: dropped
	})
	require.NoError(t, err)
	want := []media_source_tag.MediaSourceTag{
		{MediaKind: "anime", MediaID: mediaID, Source: "anilist", SourceKey: "slice of life", Name: "  Slice   of Life "},
		{MediaKind: "anime", MediaID: mediaID, Source: "anilist", SourceKey: "tag:1", Name: "tag:1", Rank: ptr[int16](0)},
		{MediaKind: "anime", MediaID: mediaID, Source: "anilist", SourceKey: "tag:5", Name: "Tragedy", Rank: ptr[int16](70), IsSpoiler: true},
		{MediaKind: "anime", MediaID: mediaID, Source: "anilist", SourceKey: "tag:9", Name: "tag:9", Rank: ptr[int16](100)},
	}
	assert.Equal(t, want, rows)

	_, err = sourceRows(taxonomy.MediaAnime, mediaID, taxonomy.SourceAniList, []taxonomy.SourceTag{{Source: "kitsu", Key: "category:1"}})
	assert.Error(t, err)
}

func TestSetSourceTags(t *testing.T) {
	db := newFakeDB()
	db.aliases[[2]string{"myanimelist", "anime:1"}] = tag_alias.TagAlias{Source: "myanimelist", SourceKey: "anime:1", TagID: ptr[int64](1)}
	svc := NewTaxonomyService(db)

	err := svc.SetSourceTags(ctx, taxonomy.MediaAnime, mediaID, taxonomy.SourceMyAnimeList, []taxonomy.SourceTag{
		{Key: "anime:40", Name: "Psychological"},
		{Key: "anime:1", Name: "Action"},
		{Key: "anime:2", Name: "Adventure"},
		{Key: "anime:2", Name: "Adventure"},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, db.txs, "one transaction")
	assert.Len(t, db.source[[3]string{"anime", mediaID, "myanimelist"}], 3)
	assert.Equal(t, []unmapped_tag.Sighting{
		{Source: "myanimelist", SourceKey: "anime:2", Name: "Adventure", MediaKind: "anime", MediaID: mediaID},
		{Source: "myanimelist", SourceKey: "anime:40", Name: "Psychological", MediaKind: "anime", MediaID: mediaID},
	}, db.seen, "only unaliased keys, once each, in key order")
	assert.Equal(t, [][2]string{{"anime", mediaID}}, db.retagMedia)

	// No tags: the source's rows are cleared and the title re-derived.
	require.NoError(t, svc.SetSourceTags(ctx, taxonomy.MediaWork, mediaID, taxonomy.SourceMyAnimeList, nil))
	assert.Empty(t, db.source[[3]string{"work", mediaID, "myanimelist"}])
	assert.Len(t, db.seen, 2)
	assert.Equal(t, [2]string{"work", mediaID}, db.retagMedia[1])
}

func TestSetSourceTagsRejectsBadInput(t *testing.T) {
	db := newFakeDB()
	svc := NewTaxonomyService(db)
	assert.Error(t, svc.SetSourceTags(ctx, "manga", mediaID, "myanimelist", nil))
	assert.Error(t, svc.SetSourceTags(ctx, taxonomy.MediaAnime, "", "myanimelist", nil))
	assert.Error(t, svc.SetSourceTags(ctx, taxonomy.MediaAnime, mediaID, "", nil))
	assert.Error(t, svc.SetSourceTags(ctx, taxonomy.MediaAnime, mediaID, "anilist", []taxonomy.SourceTag{{Source: "myanimelist", Key: "anime:1"}}))
	assert.Zero(t, db.txs)

	db.replaceErr = errors.New("boom")
	err := svc.SetSourceTags(ctx, taxonomy.MediaAnime, mediaID, "myanimelist", []taxonomy.SourceTag{{Key: "anime:1"}})
	assert.ErrorIs(t, err, db.replaceErr)
	assert.Empty(t, db.retagMedia)
}

func TestMapAlias(t *testing.T) {
	db := newFakeDB()
	db.unmapped[[2]string{"anilist", "tag:23"}] = unmapped_tag.UnmappedTag{Source: "anilist", SourceKey: "tag:23"}
	svc := NewTaxonomyService(db)

	require.NoError(t, svc.MapAlias(ctx, "anilist", "tag:23", ptr[int64](4), "admin@example"))
	assert.Equal(t, tag_alias.TagAlias{Source: "anilist", SourceKey: "tag:23", TagID: ptr[int64](4), CreatedBy: "admin@example"},
		db.aliases[[2]string{"anilist", "tag:23"}])
	assert.Empty(t, db.unmapped)
	assert.Equal(t, [][2]string{{"anilist", "tag:23"}}, db.retagKeys)

	require.NoError(t, svc.MapAlias(ctx, "anilist", "tag:23", nil, "admin@example"))
	a := db.aliases[[2]string{"anilist", "tag:23"}]
	assert.True(t, a.Ignored)
	assert.Nil(t, a.TagID)

	assert.Error(t, svc.MapAlias(ctx, "", "tag:23", nil, "x"))
	assert.Error(t, svc.MapAlias(ctx, "anilist", "", nil, "x"))
	assert.Error(t, svc.MapAlias(ctx, "anilist", "tag:23", nil, ""))
}

func TestRetag(t *testing.T) {
	db := newFakeDB()
	svc := NewTaxonomyService(db)
	require.NoError(t, svc.Retag(ctx))
	n, err := svc.RetagAll(ctx)
	require.NoError(t, err)
	assert.Equal(t, 7, n)
	assert.Equal(t, 2, db.retagAll)
}

func testFile() seed.File {
	return seed.File{
		Tags: []seed.Tag{
			{Slug: "romance", Name: "Romance", Category: "genre", Aliases: map[string][]string{
				"myanimelist": {"anime:22", "manga:22"}, "anilist": {"genre:romance"},
			}},
			{Slug: "boys-love", Name: "Boys Love", Category: "genre", Parent: "romance", Description: "BL", Aliases: map[string][]string{
				"myanimelist": {"anime:28"},
			}},
		},
		Ignore: []seed.Ref{{Source: "anilist", Key: "tag:100", Note: "format word"}},
	}
}

func TestLoad(t *testing.T) {
	db := newFakeDB()
	db.carriers = 2
	db.unmapped[[2]string{"anilist", "genre:romance"}] = unmapped_tag.UnmappedTag{}
	// An admin already has romance, renamed; it must stay as it is.
	db.tags = []tag.Tag{{ID: 1, Slug: "romance", Name: "Romance (edited)", Category: "theme"}}
	svc := NewTaxonomyService(db)

	res, err := svc.Load(ctx, testFile())
	require.NoError(t, err)
	assert.Equal(t, LoadResult{Tags: 1, Parents: 1, Aliases: 4, Ignored: 1, Retagged: 10}, res)
	assert.Equal(t, "Romance (edited)", db.tags[0].Name)
	assert.Equal(t, "theme", db.tags[0].Category)
	bl := db.tags[1]
	assert.Equal(t, "boys-love", bl.Slug)
	assert.Equal(t, ptr("BL"), bl.Description)
	assert.Equal(t, ptr[int64](1), bl.ParentID)
	assert.Equal(t, tag_alias.TagAlias{Source: "myanimelist", SourceKey: "anime:28", TagID: ptr[int64](2), CreatedBy: "seed"},
		db.aliases[[2]string{"myanimelist", "anime:28"}])
	assert.Equal(t, tag_alias.TagAlias{Source: "anilist", SourceKey: "tag:100", Ignored: true, CreatedBy: "seed"},
		db.aliases[[2]string{"anilist", "tag:100"}])
	assert.Empty(t, db.unmapped, "a newly aliased key leaves the queue")
	assert.Len(t, db.retagKeys, 5)

	// Again: nothing new, nothing retagged.
	db.retagKeys = nil
	res, err = svc.Load(ctx, testFile())
	require.NoError(t, err)
	assert.Equal(t, LoadResult{}, res)
	assert.Empty(t, db.retagKeys)
	assert.Len(t, db.parentCalls, 1)

	// An invalid file is refused before touching the database.
	txs := db.txs
	bad := testFile()
	bad.Tags[1].Parent = "nope"
	_, err = svc.Load(ctx, bad)
	assert.Error(t, err)
	assert.Equal(t, txs, db.txs)
}

func TestLoadSeedLoadsTheEmbeddedFile(t *testing.T) {
	db := newFakeDB()
	res, err := NewTaxonomyService(db).LoadSeed(ctx)
	require.NoError(t, err)
	f, err := ParseSeed(seed.TagsYAML)
	require.NoError(t, err)
	assert.Equal(t, len(f.Tags), res.Tags)
	assert.Equal(t, len(f.Ignore), res.Ignored)
	assert.Equal(t, LoadResult{}.String() != "", true)
}
