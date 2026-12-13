package catalog

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

func newMatcher() (*Matcher, *fakeData, *fakeMedia) {
	d, m := newFakeData(), newFakeMedia()
	return &Matcher{Data: d, Media: m, Log: quietLog()}, d, m
}

func TestMatchByExistingExternalID(t *testing.T) {
	mt, d, m := newMatcher()
	d.ids[key("anime", "anilist", "5114")] = external_id.ExternalID{MediaKind: "anime", Source: "anilist", SourceID: "5114", MediaID: "a1"}
	m.malIDs[5114] = "a1"

	got, err := mt.Match(context.Background(), animeRecord("5114", "5114"), false)
	require.NoError(t, err)
	assert.Equal(t, "a1", got.MediaID)
	assert.Equal(t, MatchedByExternalID, got.By)
	assert.Empty(t, m.created)
	// the MAL crossref resolved to the same title, so it is linked too
	e := d.ids[key("anime", "myanimelist", "5114")]
	assert.Equal(t, "a1", e.MediaID)
	assert.Equal(t, external_id.MatchedCrossRef, e.MatchedBy)
}

func TestMatchByCrossRefMalID(t *testing.T) {
	mt, d, m := newMatcher()
	m.malIDs[5114] = "a1"

	got, err := mt.Match(context.Background(), animeRecord("5114", "5114"), false)
	require.NoError(t, err)
	assert.Equal(t, "a1", got.MediaID)
	assert.Equal(t, MatchedByCrossRef, got.By)
	assert.Equal(t, "myanimelist:anime:5114", refString(*got.Via))

	own := d.ids[key("anime", "anilist", "5114")]
	assert.Equal(t, "a1", own.MediaID)
	assert.Equal(t, external_id.MatchedSource, own.MatchedBy)
	assert.Equal(t, "https://anilist.co/anime/5114", *own.URL)
	cross := d.ids[key("anime", "myanimelist", "5114")]
	assert.Equal(t, "a1", cross.MediaID)
	assert.Equal(t, external_id.MatchedCrossRef, cross.MatchedBy)
}

func TestMatchByCrossRefExternalID(t *testing.T) {
	mt, d, _ := newMatcher()
	d.ids[key("anime", "myanimelist", "1")] = external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "1", MediaID: "a9"}

	got, err := mt.Match(context.Background(), animeRecord("1", "1"), false)
	require.NoError(t, err)
	assert.Equal(t, "a9", got.MediaID)
	assert.Equal(t, MatchedByCrossRef, got.By)
	assert.Len(t, d.ids, 2)
}

func TestMatchCrossRefOfOtherKindIgnored(t *testing.T) {
	mt, _, m := newMatcher()
	m.malIDs[2] = "w1"
	rec := animeRecord("7", "")
	rec.CrossRefs = []Ref{{Kind: taxonomy.MediaWork, Source: taxonomy.SourceMyAnimeList, SourceID: "2"}}

	got, err := mt.Match(context.Background(), rec, false)
	require.NoError(t, err)
	assert.True(t, got.Created())
}

func TestMatchNoMatchCreates(t *testing.T) {
	mt, d, m := newMatcher()
	m.rows["unrelated"] = Values{FieldTitleEn: "English 21"} // same title: never matched by title

	got, err := mt.Match(context.Background(), animeRecord("21", "21"), false)
	require.NoError(t, err)
	assert.True(t, got.Created())
	assert.Equal(t, "new-1", got.MediaID)
	require.Len(t, m.created, 1)
	seed := m.created[0]
	assert.Equal(t, 21, *seed.MalID)
	assert.Equal(t, "TV", *seed.Type)
	assert.Equal(t, "English 21", *seed.TitleEn)
	assert.Equal(t, "Romaji 21", *seed.TitleRomaji)
	assert.Equal(t, "ネイティブ", *seed.TitleJp)
	assert.Equal(t, "new-1", d.ids[key("anime", "anilist", "21")].MediaID)
	assert.Equal(t, "new-1", d.ids[key("anime", "myanimelist", "21")].MediaID)
}

func TestMatchWithoutCrossRefCreatesOnlyOwnLink(t *testing.T) {
	mt, d, _ := newMatcher()
	got, err := mt.Match(context.Background(), animeRecord("99", ""), false)
	require.NoError(t, err)
	assert.True(t, got.Created())
	assert.Len(t, d.ids, 1)
}

func TestMatchDryRunWritesNothing(t *testing.T) {
	mt, d, m := newMatcher()
	got, err := mt.Match(context.Background(), animeRecord("21", "21"), true)
	require.NoError(t, err)
	assert.True(t, got.Created())
	assert.Empty(t, got.MediaID)
	assert.Empty(t, m.created)
	assert.Empty(t, d.ids)
}

func TestMatchConflictLeavesOtherLink(t *testing.T) {
	mt, d, _ := newMatcher()
	d.ids[key("anime", "anilist", "5")] = external_id.ExternalID{MediaKind: "anime", Source: "anilist", SourceID: "5", MediaID: "a1"}
	d.ids[key("anime", "myanimelist", "5")] = external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "5", MediaID: "a2"}

	got, err := mt.Match(context.Background(), animeRecord("5", "5"), false)
	require.NoError(t, err)
	assert.Equal(t, "a1", got.MediaID)
	require.Len(t, got.Conflicts, 1)
	assert.Equal(t, "a2", d.ids[key("anime", "myanimelist", "5")].MediaID, "never repointed")
}
