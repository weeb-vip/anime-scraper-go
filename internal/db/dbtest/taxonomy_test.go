//go:build integration

package dbtest

import (
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/media_source_tag"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/media_tag"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/tag"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/unmapped_tag"
	taxonomysvc "github.com/weeb-vip/anime-scraper-go/internal/services/taxonomy"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy/seed"
)

func resetTaxonomy(t *testing.T) {
	t.Helper()
	require.NoError(t, database.DB.Exec(`TRUNCATE tag, tag_alias, unmapped_tag, media_source_tag, media_tag
		RESTART IDENTITY CASCADE`).Error)
}

// taxonomyFixture loads two tags with MAL and AniList aliases and an ignored
// AniList tag.
func taxonomyFixture(t *testing.T) taxonomysvc.TaxonomyServiceImpl {
	t.Helper()
	resetTaxonomy(t)
	svc := taxonomysvc.NewTaxonomyService(taxonomysvc.NewStore(database))
	_, err := svc.Load(ctx(), seed.File{
		Tags: []seed.Tag{
			{Slug: "action", Name: "Action", Category: "genre", Aliases: map[string][]string{
				"myanimelist": {"anime:1"}, "anilist": {"genre:action"},
			}},
			{Slug: "tragedy", Name: "Tragedy", Category: "theme", Aliases: map[string][]string{
				"anilist": {"tag:85"}, "myanimelist": {"anime:99"},
			}},
		},
		Ignore: []seed.Ref{{Source: "anilist", Key: "tag:1000"}},
	})
	require.NoError(t, err)
	return svc
}

func tagID(t *testing.T, slug string) int64 {
	t.Helper()
	tg, err := tag.NewTagRepository(database).FindBySlug(ctx(), slug)
	require.NoError(t, err)
	require.NotNil(t, tg, slug)
	return tg.ID
}

// mediaTags is a title's media_tag rows by tag slug.
func mediaTags(t *testing.T, kind taxonomy.MediaKind, id string) map[string]media_tag.MediaTag {
	t.Helper()
	rows, err := media_tag.NewMediaTagRepository(database).FindByMedia(ctx(), string(kind), id)
	require.NoError(t, err)
	all, err := tag.NewTagRepository(database).FindAll(ctx())
	require.NoError(t, err)
	slugs := map[int64]string{}
	for _, tg := range all {
		slugs[tg.ID] = tg.Slug
	}
	out := map[string]media_tag.MediaTag{}
	for _, r := range rows {
		out[slugs[r.TagID]] = r
	}
	return out
}

func unmapped(t *testing.T, source, key string) *unmapped_tag.UnmappedTag {
	t.Helper()
	u, err := unmapped_tag.NewUnmappedTagRepository(database).Find(ctx(), source, key)
	require.NoError(t, err)
	return u
}

func TestSetSourceTagsQueuesAndDerives(t *testing.T) {
	svc := taxonomyFixture(t)
	id := uuid.NewString()

	require.NoError(t, svc.SetSourceTags(ctx(), taxonomy.MediaAnime, id, "myanimelist", []taxonomy.SourceTag{
		{Key: "anime:1", Name: "Action"},
		{Key: "anime:40", Name: "Psychological"},
		{Key: "anime:40", Name: "Psychological"},
	}))

	src, err := media_source_tag.NewMediaSourceTagRepository(database).FindByMedia(ctx(), "anime", id)
	require.NoError(t, err)
	require.Len(t, src, 2)
	assert.Equal(t, "anime:1", src[0].SourceKey)
	assert.Equal(t, "Psychological", src[1].Name)

	u := unmapped(t, "myanimelist", "anime:40")
	require.NotNil(t, u)
	assert.Equal(t, "Psychological", u.Name)
	assert.Equal(t, 1, u.SeenCount)
	assert.Equal(t, ptr("anime"), u.ExampleMediaKind)
	assert.Equal(t, ptr(id), u.ExampleMediaID)
	assert.Nil(t, unmapped(t, "myanimelist", "anime:1"), "aliased tags are not queued")

	got := mediaTags(t, taxonomy.MediaAnime, id)
	require.Len(t, got, 1)
	assert.Equal(t, []string{"myanimelist"}, []string(got["action"].Sources))
	assert.InDelta(t, 1.0, got["action"].Score, 1e-6)
	assert.False(t, got["action"].IsSpoiler)

	// Seen again on another title: counted, example moves.
	other := uuid.NewString()
	require.NoError(t, svc.SetSourceTags(ctx(), taxonomy.MediaWork, other, "myanimelist", []taxonomy.SourceTag{{Key: "anime:40", Name: "Psychological"}}))
	u = unmapped(t, "myanimelist", "anime:40")
	assert.Equal(t, 2, u.SeenCount)
	assert.Equal(t, ptr(other), u.ExampleMediaID)
	assert.Empty(t, mediaTags(t, taxonomy.MediaWork, other))
}

func TestMapAliasDequeuesAndRetagsCarriers(t *testing.T) {
	svc := taxonomyFixture(t)
	a, b, c := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, id := range []string{a, b} {
		require.NoError(t, svc.SetSourceTags(ctx(), taxonomy.MediaAnime, id, "anilist", []taxonomy.SourceTag{
			{Key: "tag:23", Name: "Female Protagonist", Rank: ptr(60)},
		}))
	}
	require.NoError(t, svc.SetSourceTags(ctx(), taxonomy.MediaAnime, c, "anilist", []taxonomy.SourceTag{{Key: "genre:action", Name: "Action"}}))
	require.NotNil(t, unmapped(t, "anilist", "tag:23"))

	tragedy := tagID(t, "tragedy")
	require.NoError(t, svc.MapAlias(ctx(), "anilist", "tag:23", &tragedy, "admin"))
	assert.Nil(t, unmapped(t, "anilist", "tag:23"))
	for _, id := range []string{a, b} {
		got := mediaTags(t, taxonomy.MediaAnime, id)
		require.Contains(t, got, "tragedy", id)
		assert.InDelta(t, 0.6, got["tragedy"].Score, 1e-6)
	}
	assert.NotContains(t, mediaTags(t, taxonomy.MediaAnime, c), "tragedy")
	assert.Equal(t, "admin", *rawString(t, `SELECT created_by FROM tag_alias WHERE source = 'anilist' AND source_key = 'tag:23'`))

	// Ignoring it takes it off every carrier again.
	require.NoError(t, svc.MapAlias(ctx(), "anilist", "tag:23", nil, "admin"))
	assert.Empty(t, mediaTags(t, taxonomy.MediaAnime, a))
	assert.Empty(t, mediaTags(t, taxonomy.MediaAnime, b))
	assert.Nil(t, unmapped(t, "anilist", "tag:23"))
}

func TestDerivationScoresSpoilersAndReplacement(t *testing.T) {
	svc := taxonomyFixture(t)
	id := uuid.NewString()

	require.NoError(t, svc.SetSourceTags(ctx(), taxonomy.MediaAnime, id, "anilist", []taxonomy.SourceTag{
		{Key: "tag:85", Name: "Tragedy", Rank: ptr(80), Spoiler: true},
		{Key: "genre:action", Name: "Action"},
		{Key: "tag:1000", Name: "Ignored thing", Rank: ptr(90)},
	}))
	require.NoError(t, svc.SetSourceTags(ctx(), taxonomy.MediaAnime, id, "myanimelist", []taxonomy.SourceTag{
		{Key: "anime:99", Name: "Tragedy"},
		{Key: "anime:1", Name: "Action"},
	}))

	got := mediaTags(t, taxonomy.MediaAnime, id)
	require.Len(t, got, 2, "the ignored tag contributes nothing")
	tr := got["tragedy"]
	assert.Equal(t, []string{"anilist", "myanimelist"}, []string(tr.Sources))
	// MAL's unranked 1.0 is the strongest; a second source adds 0.1, capped at 1.
	assert.InDelta(t, 1.0, tr.Score, 1e-6)
	assert.True(t, tr.IsSpoiler, "spoiler if any source says so")
	assert.Nil(t, unmapped(t, "anilist", "tag:1000"), "ignored tags are not queued")

	// MAL drops tragedy: AniList's rank 80 alone.
	require.NoError(t, svc.SetSourceTags(ctx(), taxonomy.MediaAnime, id, "myanimelist", []taxonomy.SourceTag{{Key: "anime:1", Name: "Action"}}))
	tr = mediaTags(t, taxonomy.MediaAnime, id)["tragedy"]
	assert.Equal(t, []string{"anilist"}, []string(tr.Sources))
	assert.InDelta(t, 0.8, tr.Score, 1e-6)

	// AniList rank 80 + a weaker MAL row: 0.8 + 0.1.
	require.NoError(t, svc.SetSourceTags(ctx(), taxonomy.MediaAnime, id, "myanimelist", []taxonomy.SourceTag{
		{Key: "anime:99", Name: "Tragedy", Rank: ptr(30)},
	}))
	got = mediaTags(t, taxonomy.MediaAnime, id)
	assert.InDelta(t, 0.9, got["tragedy"].Score, 1e-6, "AniList rank 80 + a second source")
	assert.Equal(t, []string{"anilist", "myanimelist"}, []string(got["tragedy"].Sources))
	assert.Equal(t, []string{"anilist"}, []string(got["action"].Sources))

	// AniList replaces its tags: what only it carried goes.
	require.NoError(t, svc.SetSourceTags(ctx(), taxonomy.MediaAnime, id, "anilist", nil))
	got = mediaTags(t, taxonomy.MediaAnime, id)
	assert.NotContains(t, got, "action")
	assert.Equal(t, []string{"myanimelist"}, []string(got["tragedy"].Sources))
	assert.InDelta(t, 0.3, got["tragedy"].Score, 1e-6)
	assert.False(t, got["tragedy"].IsSpoiler)
}

func TestRetagLeavesUnchangedRowsAndClearsOrphans(t *testing.T) {
	svc := taxonomyFixture(t)
	id := uuid.NewString()
	require.NoError(t, svc.SetSourceTags(ctx(), taxonomy.MediaAnime, id, "myanimelist", []taxonomy.SourceTag{{Key: "anime:1", Name: "Action"}}))
	before := *rawString(t, `SELECT updated_at::text FROM media_tag WHERE media_id = ?`, id)
	tick()
	n, err := svc.RetagAll(ctx())
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, before, *rawString(t, `SELECT updated_at::text FROM media_tag WHERE media_id = ?`, id), "unchanged rows keep updated_at")

	// Source rows gone behind the service's back: retag_all clears media_tag.
	require.NoError(t, database.DB.Exec(`DELETE FROM media_source_tag WHERE media_id = ?`, id).Error)
	require.NoError(t, svc.Retag(ctx()))
	assert.Empty(t, mediaTags(t, taxonomy.MediaAnime, id))

	assert.Equal(t, int64(0), rawInt(t, `SELECT retag_source_key('anilist', 'tag:404')`))
}

func TestConcurrentSourcesOnOneTitle(t *testing.T) {
	svc := taxonomyFixture(t)
	for i := 0; i < 10; i++ {
		id := uuid.NewString()
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for j, st := range []struct {
			source string
			tags   []taxonomy.SourceTag
		}{
			{"myanimelist", []taxonomy.SourceTag{{Key: "anime:1"}}},
			{"anilist", []taxonomy.SourceTag{{Key: "tag:85", Rank: ptr(70)}}},
		} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[j] = svc.SetSourceTags(ctx(), taxonomy.MediaAnime, id, st.source, st.tags)
			}()
		}
		wg.Wait()
		require.NoError(t, errs[0])
		require.NoError(t, errs[1])
		got := mediaTags(t, taxonomy.MediaAnime, id)
		assert.Contains(t, got, "action")
		assert.Contains(t, got, "tragedy")
	}
}

func TestSeedLoadIsIdempotentAndKeepsAdminEdits(t *testing.T) {
	resetTaxonomy(t)
	svc := taxonomysvc.NewTaxonomyService(taxonomysvc.NewStore(database))
	f := seed.File{
		Tags: []seed.Tag{
			{Slug: "romance", Name: "Romance", Category: "genre", Aliases: map[string][]string{"myanimelist": {"anime:22"}}},
			{Slug: "boys-love", Name: "Boys Love", Category: "genre", Parent: "romance", Adult: false, Description: "BL",
				Aliases: map[string][]string{"myanimelist": {"anime:28"}}},
		},
		Ignore: []seed.Ref{{Source: "anilist", Key: "tag:1000"}},
	}
	// A title already carries a tag the seed is about to alias.
	id := uuid.NewString()
	require.NoError(t, svc.SetSourceTags(ctx(), taxonomy.MediaAnime, id, "myanimelist", []taxonomy.SourceTag{{Key: "anime:22", Name: "Romance"}}))
	require.NotNil(t, unmapped(t, "myanimelist", "anime:22"))

	res, err := svc.Load(ctx(), f)
	require.NoError(t, err)
	assert.Equal(t, taxonomysvc.LoadResult{Tags: 2, Parents: 1, Aliases: 2, Ignored: 1, Retagged: 1}, res)
	assert.Contains(t, mediaTags(t, taxonomy.MediaAnime, id), "romance")
	assert.Nil(t, unmapped(t, "myanimelist", "anime:22"))
	assert.Equal(t, tagID(t, "romance"), rawInt(t, `SELECT parent_id FROM tag WHERE slug = 'boys-love'`))
	assert.Equal(t, "seed", *rawString(t, `SELECT created_by FROM tag_alias WHERE source_key = 'anime:28'`))
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM tag_alias WHERE ignored AND tag_id IS NULL`))

	// An admin renames a tag, detaches the child and remaps an alias.
	require.NoError(t, database.DB.Exec(`UPDATE tag SET name = 'Love' WHERE slug = 'romance'`).Error)
	require.NoError(t, database.DB.Exec(`UPDATE tag SET parent_id = NULL WHERE slug = 'boys-love'`).Error)
	require.NoError(t, svc.MapAlias(ctx(), "myanimelist", "anime:28", nil, "admin"))

	res, err = svc.Load(ctx(), f)
	require.NoError(t, err)
	assert.Equal(t, taxonomysvc.LoadResult{}, res)
	assert.Equal(t, "Love", *rawString(t, `SELECT name FROM tag WHERE slug = 'romance'`))
	assert.Nil(t, rawString(t, `SELECT parent_id::text FROM tag WHERE slug = 'boys-love'`))
	assert.Equal(t, "admin", *rawString(t, `SELECT created_by FROM tag_alias WHERE source_key = 'anime:28'`))
	assert.Equal(t, int64(2), rawInt(t, `SELECT count(*) FROM tag`))
	assert.Equal(t, int64(3), rawInt(t, `SELECT count(*) FROM tag_alias`))

	// The embedded file loads on top, twice, without errors.
	_, err = svc.LoadSeed(ctx())
	require.NoError(t, err)
	res, err = svc.LoadSeed(ctx())
	require.NoError(t, err)
	assert.Equal(t, taxonomysvc.LoadResult{}, res)
}
