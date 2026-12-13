package mangaupdates

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/httpapi"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// testdata holds real answers of GET /v1/series/{id}, recorded 2026-12-13:
// One Piece (55099564912, ongoing) and Hagane no Renkinjutsushi
// (19001585632, complete, with other editions in its status).

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return b
}

func TestParseID(t *testing.T) {
	for in, want := range map[string]string{
		"55099564912":       "55099564912",
		"pb8uwds":           "55099564912",
		"PB8UWDS":           "55099564912",
		"pb8uwds/one-piece": "55099564912",
		"https://www.mangaupdates.com/series/pb8uwds/one-piece":   "55099564912",
		"https://www.mangaupdates.com/series.html?id=48911469395": "48911469395",
		" 19001585632 ": "19001585632",
		"8q91xb4":       "19001585632",
	} {
		got, err := ParseID(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"33", "123456"} {
		_, err := ParseID(in)
		assert.ErrorIs(t, err, ErrLegacyID, in)
	}
	for _, in := range []string{"", "pb8uw-ds", "https://www.mangaupdates.com/author/e5v2cyo/oda", "0"} {
		_, err := ParseID(in)
		assert.Error(t, err, in)
	}
	assert.Equal(t, "pb8uwds", Slug("55099564912"))
}

func TestParseStatus(t *testing.T) {
	str := func(s string) *string { return &s }
	num := func(n int) *int { return &n }
	for in, want := range map[string]Status{
		"116 Volumes (Ongoing)  \n": {Status: str("RELEASING"), Volumes: num(116)},
		"27 Volumes (Complete)  \n18 Kanzenban Volumes (Complete)  \n150 Webtoon Chapters (Ongoing)": {Status: str("FINISHED"), Volumes: num(27)},
		"1 Volume (Complete)":                              {Status: str("FINISHED"), Volumes: num(1)},
		"150 Chapters (Complete)":                          {Status: str("FINISHED"), Chapters: num(150)},
		"\n12 Volumes (Hiatus)":                            {Status: str("HIATUS"), Volumes: num(12)},
		"3 Volumes (Cancelled)":                            {Status: str("CANCELLED"), Volumes: num(3)},
		"5 Volumes (Discontinued)":                         {Status: str("CANCELLED"), Volumes: num(5)},
		"4 Volumes (Incomplete)":                           {Volumes: num(4)},
		"9 Volumes (Incomplete due to the author's death)": {Volumes: num(9)},
		"2 Volumes (Completed)":                            {Status: str("FINISHED"), Volumes: num(2)},
		"(Ongoing)":                                        {Status: str("RELEASING")},
		"27 Volumes (Complete) + 3 Side Stories":           {Status: str("FINISHED"), Volumes: num(27)},
		"150 Chapters (Ongoing) (Scanlated)":               {Status: str("RELEASING"), Chapters: num(150)},
		"Complete":                                         {Status: str("FINISHED")},
		"Ongoing":                                          {Status: str("RELEASING")},
		"14 Volumes":                                       {Volumes: num(14)},
		"":                                                 {},
		"Ongoing in Weekly Shounen Jump":                   {},
	} {
		assert.Equal(t, want, ParseStatus(in), "%q", in)
	}
}

func TestMapSeriesOngoing(t *testing.T) {
	rec, err := MapSeries(fixture(t, "series_55099564912.json"))
	require.NoError(t, err)
	assert.Equal(t, catalog.Ref{Kind: taxonomy.MediaWork, Source: "mangaupdates", SourceID: "55099564912"}, rec.Ref)
	assert.Equal(t, "https://www.mangaupdates.com/series/pb8uwds/one-piece", rec.URL)
	assert.Equal(t, "RELEASING", *rec.Status)
	assert.Equal(t, 116, *rec.Volumes)
	assert.Nil(t, rec.Chapters, "latest_chapter is not a chapter count")
	assert.Equal(t, "MANGA", *rec.Format)
	assert.Equal(t, catalog.Title{Lang: "romaji", Text: "One Piece"}, rec.Titles[0])
	assert.Nil(t, rec.Synopsis)
	assert.Nil(t, rec.ImageURL)
	assert.Empty(t, rec.CrossRefs, "MangaUpdates names no other catalog's ids")
	assert.InDelta(t, 8.89, *rec.Score, 0.001)
	var keys []string
	for _, tg := range rec.Tags {
		assert.Equal(t, "mangaupdates", tg.Source)
		keys = append(keys, tg.Key)
	}
	assert.Equal(t, []string{"genre:action", "genre:adventure", "genre:comedy", "genre:drama", "genre:fantasy", "genre:shounen"}, keys)

	vals, err := catalog.RecordValues(context.Background(), taxonomy.MediaWork, rec, nil)
	require.NoError(t, err)
	assert.Equal(t, "Publishing", vals[catalog.FieldStatus], "in MAL's words")
	assert.Equal(t, 116, vals[catalog.FieldVolumes])
}

func TestMapSeriesComplete(t *testing.T) {
	rec, err := MapSeries(fixture(t, "series_19001585632.json"))
	require.NoError(t, err)
	assert.Equal(t, "FINISHED", *rec.Status, "the first line is the original release")
	assert.Equal(t, 27, *rec.Volumes)
	assert.Nil(t, rec.Chapters)
	vals, err := catalog.RecordValues(context.Background(), taxonomy.MediaWork, rec, nil)
	require.NoError(t, err)
	assert.Equal(t, "Finished", vals[catalog.FieldStatus])
	assert.Contains(t, keysOf(rec.Tags), "genre:sci-fi")
}

func keysOf(tags []taxonomy.SourceTag) []string {
	var out []string
	for _, t := range tags {
		out = append(out, t.Key)
	}
	return out
}

func TestPayloadDropsVolatileFields(t *testing.T) {
	p, err := Payload(fixture(t, "series_55099564912.json"))
	require.NoError(t, err)
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(p, &m))
	assert.NotContains(t, m, "rank")
	assert.NotContains(t, m, "recommendations")
	assert.Contains(t, m, "status")
	assert.Contains(t, m, "genres")
}

func testClient(t *testing.T, h http.HandlerFunc) *httpapi.Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := NewClient(0, logger.New(logger.LevelError, io.Discard))
	assert.Equal(t, DefaultPerMinute, c.PerMinute())
	c.BaseURL = srv.URL + "/v1"
	c.Unlimited()
	c.SetClock(time.Now, func(context.Context, time.Duration) error { return nil })
	return c
}

func TestSourceFetchAndDiscover(t *testing.T) {
	var paths []string
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		assert.Equal(t, httpapi.UserAgent, r.Header.Get("User-Agent"))
		switch r.URL.Path {
		case "/v1/series/55099564912", "/v1/series/11111111111":
			// 11111111111 was merged into 55099564912.
			_, _ = w.Write(fixture(t, "series_55099564912.json"))
		case "/v1/series/42424242424":
			// A 404 that is not MangaUpdates' answer (a proxy's page).
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("<html>404 Not Found</html>"))
		case "/v1/series/43434343434":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"status":"exception","reason":"Series not found"}`))
		default:
			// MangaUpdates' own 404 for a missing series: empty, text/html.
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusNotFound)
		}
	})
	var limits []int
	src := NewSource(c, func(_ context.Context, limit int) ([]string, error) {
		limits = append(limits, limit)
		return []string{"55099564912", "19001585632", "junk"}, nil
	})
	assert.True(t, src.MatchOnly())
	assert.Equal(t, []taxonomy.MediaKind{taxonomy.MediaWork}, src.Kinds())

	f, err := src.FetchPayload(context.Background(), catalog.Ref{Kind: taxonomy.MediaWork, Source: "mangaupdates", SourceID: "55099564912"})
	require.NoError(t, err)
	assert.Equal(t, "55099564912", f.Record.Ref.SourceID)
	assert.NotContains(t, string(f.Payload), `"rank"`)

	// A merged series answers as the series it was merged into.
	_, err = src.FetchPayload(context.Background(), catalog.Ref{Kind: taxonomy.MediaWork, SourceID: "11111111111"})
	var moved *catalog.MovedError
	require.ErrorAs(t, err, &moved)
	assert.Equal(t, "11111111111", moved.From.SourceID)
	assert.Equal(t, "55099564912", moved.Fetched.Record.Ref.SourceID)
	assert.NotEmpty(t, moved.Fetched.Payload)
	paths = paths[:len(paths)-1]

	// A 404 is the source saying the series is gone.
	_, err = src.Fetch(context.Background(), catalog.Ref{Kind: taxonomy.MediaWork, SourceID: "19001585632"})
	assert.ErrorIs(t, err, ErrNotFound)
	assert.ErrorIs(t, err, catalog.ErrGone)
	// Raw input is refused: only --ids parses it (ParseID).
	_, err = src.Fetch(context.Background(), catalog.Ref{Kind: taxonomy.MediaWork, SourceID: "pb8uwds"})
	assert.Error(t, err)
	assert.Equal(t, []string{"/v1/series/55099564912", "/v1/series/19001585632"}, paths, "raw input is never requested")
	// A 404 with a body (HTML or JSON) is not the series being gone.
	for _, id := range []string{"42424242424", "43434343434"} {
		_, err = src.Fetch(context.Background(), catalog.Ref{Kind: taxonomy.MediaWork, SourceID: id})
		assert.ErrorIs(t, err, ErrNotFound)
		assert.NotErrorIs(t, err, catalog.ErrGone, id)
	}
	paths = paths[:len(paths)-2]

	// Canonical ids are asked for as they are, however many digits: a
	// 7-digit id is not read as a slug, a 6-digit one not as a legacy id.
	paths = nil
	for _, id := range []string{"1234567", "13368"} {
		_, err = src.Fetch(context.Background(), catalog.Ref{Kind: taxonomy.MediaWork, SourceID: id})
		assert.ErrorIs(t, err, catalog.ErrGone)
	}
	assert.Equal(t, []string{"/v1/series/1234567", "/v1/series/13368"}, paths)

	refs, err := src.Discover(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaWork, Limit: 5})
	require.NoError(t, err)
	assert.Equal(t, []int{5}, limits)
	require.Len(t, refs, 2, "junk ids dropped")
	assert.Equal(t, "19001585632", refs[1].SourceID)

	since := time.Now()
	_, err = src.Discover(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaWork, UpdatedSince: &since})
	assert.Error(t, err)
	_, err = src.Discover(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaAnime})
	assert.Error(t, err)
}

// seriesGoneBody is MangaUpdates' 404 for a missing series, as observed on
// 2026-12-13: no content at all (content-type text/html).
const seriesGoneBody = ""

func TestSeriesNotFound(t *testing.T) {
	assert.True(t, seriesNotFound(nil))
	assert.True(t, seriesNotFound([]byte("")))
	assert.True(t, seriesNotFound([]byte(" \n")))
	assert.False(t, seriesNotFound([]byte(`<html>404 Not Found</html>`)), "another host's or a CDN's page")
	assert.False(t, seriesNotFound([]byte(`{"status":"exception","reason":"The requested series does not exist."}`)), "a JSON error is not the observed answer")
}

func TestPayloadDropsRatingsAndUploads(t *testing.T) {
	got, err := Payload(json.RawMessage(`{"series_id":1,"title":"T","bayesian_rating":7.5,"rating_votes":10,"latest_chapter":99,"last_updated":{"timestamp":1},"rank":{}}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"series_id":1,"title":"T"}`, string(got))
}
