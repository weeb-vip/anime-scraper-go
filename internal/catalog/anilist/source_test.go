package anilist

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

func mediaOf(t *testing.T, name string) json.RawMessage {
	t.Helper()
	var r struct {
		Data struct {
			Media json.RawMessage `json:"Media"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(fixture(t, name), &r))
	return r.Data.Media
}

func tagByKey(rec *catalog.Record, key string) *taxonomy.SourceTag {
	for i := range rec.Tags {
		if rec.Tags[i].Key == key {
			return &rec.Tags[i]
		}
	}
	return nil
}

func TestMapAnime(t *testing.T) {
	rec, err := MapMedia(mediaOf(t, "media_5114_anime.json"))
	require.NoError(t, err)

	assert.Equal(t, catalog.Ref{Kind: taxonomy.MediaAnime, Source: "anilist", SourceID: "5114"}, rec.Ref)
	assert.Equal(t, "https://anilist.co/anime/5114", rec.URL)
	assert.Equal(t, []catalog.Title{
		{Lang: "romaji", Text: "Hagane no Renkinjutsushi: FULLMETAL ALCHEMIST"},
		{Lang: "en", Text: "Fullmetal Alchemist: Brotherhood"},
		{Lang: "ja", Text: "鋼の錬金術師 FULLMETAL ALCHEMIST"},
	}, rec.Titles[:3])
	assert.Equal(t, "synonym", rec.Titles[3].Lang)
	assert.Equal(t, "FMA", rec.Titles[3].Text)

	require.NotNil(t, rec.Synopsis)
	assert.True(t, strings.HasPrefix(*rec.Synopsis, "\"In order for something to be obtained, something of equal value must be lost.\"\n\nAlchemy is bound"), *rec.Synopsis)
	assert.NotContains(t, *rec.Synopsis, "<br>")

	assert.Equal(t, "TV", *rec.Format)
	assert.Equal(t, "FINISHED", *rec.Status)
	assert.Equal(t, &catalog.Date{Year: 2009, Month: 4, Day: 5}, rec.StartDate)
	assert.Equal(t, 2010, rec.EndDate.Year)
	assert.Equal(t, 64, *rec.Episodes)
	assert.Equal(t, 25, *rec.DurationMin)
	assert.Nil(t, rec.Chapters)
	assert.Contains(t, *rec.ImageURL, "/cover/large/")
	assert.Equal(t, extraLargeWidth, *rec.ImageWidth)
	assert.NotNil(t, rec.Score)
	assert.NotNil(t, rec.Popularity)

	assert.Equal(t, []catalog.Ref{{Kind: taxonomy.MediaAnime, Source: "myanimelist", SourceID: "5114"}}, rec.CrossRefs)

	genre := tagByKey(rec, "genre:action")
	require.NotNil(t, genre, "genres keyed by KeyFor(name)")
	assert.Equal(t, "Action", genre.Name)
	assert.Nil(t, genre.Rank)
	for _, tg := range rec.Tags {
		assert.Equal(t, "anilist", tg.Source)
		if strings.HasPrefix(tg.Key, "tag:") {
			require.NotNil(t, tg.Rank, tg.Name)
		}
	}

	var sawRelation bool
	for _, r := range rec.Relations {
		assert.Equal(t, strings.ToLower(r.Type), r.Type)
		assert.Equal(t, "anilist", r.Ref.Source)
		if r.Type == "source" {
			sawRelation = true
			assert.Equal(t, taxonomy.MediaWork, r.Ref.Kind)
		}
	}
	assert.True(t, sawRelation, "FMA:B's source is the manga")
}

func TestMapTagSpoilers(t *testing.T) {
	raw := `{"id":1,"type":"ANIME","title":{"romaji":"X"},"coverImage":{},"relations":{"edges":[]},
		"tags":[{"id":5,"name":"Twist","rank":80,"isMediaSpoiler":true,"isGeneralSpoiler":false},
		        {"id":6,"name":"Death","rank":60,"isMediaSpoiler":false,"isGeneralSpoiler":true},
		        {"id":7,"name":"School","rank":90,"isMediaSpoiler":false,"isGeneralSpoiler":false}],
		"genres":["Slice of Life"]}`
	rec, err := MapMedia(json.RawMessage(raw))
	require.NoError(t, err)
	assert.True(t, tagByKey(rec, "tag:5").Spoiler)
	assert.True(t, tagByKey(rec, "tag:6").Spoiler)
	assert.False(t, tagByKey(rec, "tag:7").Spoiler)
	assert.Equal(t, 90, *tagByKey(rec, "tag:7").Rank)
	assert.NotNil(t, tagByKey(rec, "genre:slice of life"))
	assert.Empty(t, rec.CrossRefs, "no idMal")
}

func TestMapManga(t *testing.T) {
	rec, err := MapMedia(mediaOf(t, "media_30002_manga.json"))
	require.NoError(t, err)
	assert.Equal(t, catalog.Ref{Kind: taxonomy.MediaWork, Source: "anilist", SourceID: "30002"}, rec.Ref)
	assert.Equal(t, "Berserk", rec.Titles[0].Text)
	assert.Equal(t, "MANGA", *rec.Format)
	assert.Equal(t, "RELEASING", *rec.Status)
	assert.Nil(t, rec.EndDate)
	assert.Equal(t, []catalog.Ref{{Kind: taxonomy.MediaWork, Source: "myanimelist", SourceID: "2"}}, rec.CrossRefs)
	assert.Equal(t, "adaptation", rec.Relations[0].Type)
	assert.Equal(t, taxonomy.MediaAnime, rec.Relations[0].Ref.Kind)
}

func TestMapPartialDatesAndFallbackImage(t *testing.T) {
	raw := `{"id":2,"type":"ANIME","title":{"romaji":"Y"},"relations":{"edges":[]},
		"startDate":{"year":2027,"month":4,"day":null},"endDate":{"year":2028,"month":null,"day":null},
		"coverImage":{"extraLarge":null,"large":"https://img/large.jpg"}}`
	rec, err := MapMedia(json.RawMessage(raw))
	require.NoError(t, err)
	assert.Equal(t, &catalog.Date{Year: 2027, Month: 4}, rec.StartDate)
	assert.Equal(t, &catalog.Date{Year: 2028}, rec.EndDate)
	assert.Equal(t, "https://img/large.jpg", *rec.ImageURL)
	assert.Equal(t, largeWidth, *rec.ImageWidth)
	assert.Nil(t, rec.Synopsis)
}

func TestStripHTML(t *testing.T) {
	assert.Equal(t, "One.\n\nTwo & three, italic.\nFour.",
		StripHTML("One.\n<br><br>\nTwo &amp; three, <i>italic</i>.<br>\nFour.  \n\n\n"))
	assert.Equal(t, "", StripHTML("<br>"))
}

func TestParseSeason(t *testing.T) {
	s, y, err := ParseSeason("winter_2027")
	require.NoError(t, err)
	assert.Equal(t, "WINTER", s)
	assert.Equal(t, 2027, y)
	for _, bad := range []string{"2027", "AUTUMN_2027", "WINTER_x"} {
		_, _, err := ParseSeason(bad)
		assert.Error(t, err, bad)
	}
}

func TestSourceFetch(t *testing.T) {
	srv, seen := fixtureServer(t)
	c, _ := newTestClient(t, srv.URL)
	src := NewSource(c)

	f, err := src.FetchPayload(context.Background(), catalog.Ref{Kind: taxonomy.MediaWork, Source: "anilist", SourceID: "30002"})
	require.NoError(t, err)
	assert.Equal(t, "30002", f.Record.Ref.SourceID)
	assert.JSONEq(t, string(mediaOf(t, "media_30002_manga.json")), string(f.Payload), "payload is the raw Media")
	assert.Equal(t, "MANGA", (*seen)[0].Variables["type"])

	_, err = src.Fetch(context.Background(), catalog.Ref{Kind: taxonomy.MediaAnime, SourceID: "1"})
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestSourceFetchBatch(t *testing.T) {
	srv, seen := fixtureServer(t)
	c, _ := newTestClient(t, srv.URL)
	got, err := NewSource(c).FetchBatch(context.Background(), taxonomy.MediaAnime, []string{"5114", "21"})
	require.NoError(t, err)
	require.Len(t, got, 2)
	ids := []string{got[0].Record.Ref.SourceID, got[1].Record.Ref.SourceID}
	assert.ElementsMatch(t, []string{"5114", "21"}, ids)
	require.Len(t, *seen, 1, "one request for both")
	assert.Equal(t, []any{5114.0, 21.0}, (*seen)[0].Variables["ids"])
}

func TestDiscoverSeason(t *testing.T) {
	srv, seen := fixtureServer(t)
	c, _ := newTestClient(t, srv.URL)
	src := NewSource(c)
	var got []catalog.Fetched
	err := src.DiscoverRecords(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, Season: "WINTER_2027"},
		func(f catalog.Fetched) error { got = append(got, f); return nil })
	require.NoError(t, err)
	assert.Len(t, got, 3)
	require.Len(t, *seen, 2, "follows hasNextPage until an empty page")
	v := (*seen)[0].Variables
	assert.Equal(t, "WINTER", v["season"])
	assert.Equal(t, 2027.0, v["seasonYear"])
	assert.Equal(t, 50.0, v["perPage"])
	assert.Equal(t, 2.0, (*seen)[1].Variables["page"])

	refs, err := src.Discover(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, Season: "WINTER_2027", Limit: 2})
	require.NoError(t, err)
	assert.Len(t, refs, 2)
}

func TestDiscoverUpdatedSinceStopsAtOlder(t *testing.T) {
	srv, seen := fixtureServer(t)
	c, _ := newTestClient(t, srv.URL)
	// The fixture's updatedAt values: 1797175879, 1797175857, 1797175704.
	since := time.Unix(1797175800, 0)
	var got []string
	err := NewSource(c).DiscoverRecords(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, UpdatedSince: &since},
		func(f catalog.Fetched) error { got = append(got, f.Record.Ref.SourceID); return nil })
	require.NoError(t, err)
	assert.Equal(t, []string{"168116", "153344"}, got)
	assert.Len(t, *seen, 1, "stopped without fetching page 2")
}

func TestDiscoverNeedsAQuery(t *testing.T) {
	c, _ := newTestClient(t, "http://unused")
	err := NewSource(c).DiscoverRecords(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaAnime}, nil)
	assert.Error(t, err)
	err = NewSource(c).DiscoverRecords(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaWork, Season: "WINTER_2027"}, nil)
	assert.Error(t, err)
}
