package mangadex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/httpapi"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// testdata/manga_list_2_13.json is a real answer of GET /manga with
// ids[] = Berserk and One Piece (MAL 2 and 13), recorded 2026-12-13.

const (
	berserkID  = "801513ba-a712-498c-8f57-cae55b38cc92"
	onePieceID = "a1c7c817-4e59-43b7-9365-09675a149a6f"
)

func fixtureList(t *testing.T) []json.RawMessage {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "manga_list_2_13.json"))
	require.NoError(t, err)
	var c collection
	require.NoError(t, json.Unmarshal(b, &c))
	require.Len(t, c.Data, 2)
	return c.Data
}

func fixtureManga(t *testing.T, id string) json.RawMessage {
	t.Helper()
	for _, raw := range fixtureList(t) {
		if _, got := updatedAt(raw); got == id {
			return raw
		}
	}
	t.Fatalf("no %s in the fixture", id)
	return nil
}

func TestMapManga(t *testing.T) {
	rec, err := MapManga(fixtureManga(t, onePieceID))
	require.NoError(t, err)
	assert.Equal(t, catalog.Ref{Kind: taxonomy.MediaWork, Source: "mangadex", SourceID: onePieceID}, rec.Ref)
	assert.Equal(t, "https://mangadex.org/title/"+onePieceID, rec.URL)
	assert.Equal(t, catalog.Title{Lang: "romaji", Text: "One Piece"}, rec.Titles[0])
	assert.Equal(t, "RELEASING", *rec.Status)
	assert.Equal(t, []catalog.Ref{
		{Kind: taxonomy.MediaWork, Source: "myanimelist", SourceID: "13"},
		{Kind: taxonomy.MediaWork, Source: "mangaupdates", SourceID: "55099564912"}, // "pb8uwds"
	}, rec.CrossRefs, "no AniList crossref")
	require.Len(t, rec.Tags, 8)
	for _, tg := range rec.Tags {
		assert.Equal(t, "mangadex", tg.Source)
		assert.Regexp(t, `^tag:[0-9a-f-]{36}$`, tg.Key)
		assert.NotEmpty(t, tg.Name)
	}
	assert.Nil(t, rec.Chapters)
	assert.Nil(t, rec.Volumes)
	assert.Nil(t, rec.ImageURL)

	rec, err = MapManga(fixtureManga(t, berserkID))
	require.NoError(t, err)
	assert.Equal(t, "2", rec.CrossRefs[0].SourceID)
	assert.Equal(t, "51239621230", rec.CrossRefs[1].SourceID, `"njeqwry" in base36`)
}

func TestParseLinks(t *testing.T) {
	assert.Equal(t, Links{}, ParseLinks(json.RawMessage(`[]`)), "MangaDex writes [] for no links")
	assert.Equal(t, Links{}, ParseLinks(json.RawMessage(`null`)))
	assert.Equal(t, Links{}, ParseLinks(nil))
	assert.Equal(t, Links{MAL: 2, AniList: 30002, MangaUpdates: "51239621230"},
		ParseLinks(json.RawMessage(`{"mal":"2","al":"30002","mu":"njeqwry"}`)))
	// Old numeric MangaUpdates ids (all digits, up to six) are refused, not
	// decoded as slugs; a seven-character slug is read as base36, digits or
	// not.
	assert.Equal(t, Links{MAL: 2, OldMU: "33"}, ParseLinks(json.RawMessage(`{"mal":"2","mu":"33"}`)))
	assert.Equal(t, Links{OldMU: "153598"}, ParseLinks(json.RawMessage(`{"mu":"153598"}`)))
	assert.Equal(t, Links{MangaUpdates: "2302946863"}, ParseLinks(json.RawMessage(`{"mu":"1234567"}`)))
	// Eight or more digits are the decimal id, not a slug.
	assert.Equal(t, Links{MangaUpdates: "55099564912"}, ParseLinks(json.RawMessage(`{"mu":"55099564912"}`)))
	// Each link on its own: a null (or a number) does not drop the others.
	assert.Equal(t, Links{MAL: 13, MangaUpdates: "55099564912"}, ParseLinks(json.RawMessage(`{"mal":"13","mu":"pb8uwds","raw":null}`)))
	assert.Equal(t, Links{MangaUpdates: "55099564912"}, ParseLinks(json.RawMessage(`{"mal":13,"mu":"pb8uwds"}`)))
	assert.Equal(t, Links{MangaUpdates: "55099564912"}, ParseLinks(json.RawMessage(`{"mu":"pb8uwds"}`)))
	assert.Equal(t, Links{}, ParseLinks(json.RawMessage(`{"mal":"x","mu":"!"}`)))
}

func TestMapMangaRejectsOtherObjects(t *testing.T) {
	_, err := MapManga(json.RawMessage(`{"id":"x","type":"chapter"}`))
	assert.Error(t, err)
	_, err = MapManga(json.RawMessage(`{"type":"manga"}`))
	assert.Error(t, err)
}

func TestPayloadDropsVolatileFields(t *testing.T) {
	p, err := Payload(fixtureManga(t, berserkID))
	require.NoError(t, err)
	var m struct {
		Attributes    map[string]json.RawMessage `json:"attributes"`
		Relationships json.RawMessage            `json:"relationships"`
	}
	require.NoError(t, json.Unmarshal(p, &m))
	assert.Nil(t, m.Relationships)
	assert.NotContains(t, m.Attributes, "latestUploadedChapter")
	assert.NotContains(t, m.Attributes, "updatedAt")
	assert.Contains(t, m.Attributes, "links")
}

func testSource(t *testing.T, h http.HandlerFunc) *Source {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := NewClient(0, logger.New(logger.LevelError, io.Discard))
	assert.Equal(t, DefaultPerMinute, c.PerMinute())
	c.BaseURL = srv.URL
	c.Unlimited()
	c.SetClock(time.Now, func(context.Context, time.Duration) error { return nil })
	return NewSource(c)
}

func TestFetchBatchAndFetch(t *testing.T) {
	list := fixtureList(t)
	s := testSource(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, httpapi.UserAgent, r.Header.Get("User-Agent"))
		switch r.URL.Path {
		case "/manga":
			q := r.URL.Query()
			assert.ElementsMatch(t, []string{berserkID, onePieceID}, q["ids[]"])
			assert.Equal(t, contentRatings, q["contentRating[]"])
			_ = json.NewEncoder(w).Encode(collection{Data: list, Limit: 100, Total: 2})
		case "/manga/" + berserkID:
			_ = json.NewEncoder(w).Encode(map[string]any{"result": "ok", "data": list[0]})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	got, err := s.FetchBatch(context.Background(), taxonomy.MediaWork, []string{berserkID, onePieceID})
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.NotEmpty(t, got[0].Payload)

	rec, err := s.Fetch(context.Background(), catalog.Ref{Kind: taxonomy.MediaWork, SourceID: berserkID})
	require.NoError(t, err)
	assert.Equal(t, berserkID, rec.Ref.SourceID)

	_, err = s.FetchBatch(context.Background(), taxonomy.MediaWork, []string{"42"})
	assert.Error(t, err)
	_, err = s.Fetch(context.Background(), catalog.Ref{Kind: taxonomy.MediaWork, SourceID: "a1c7c817-4e59-43b7-9365-000000000000"})
	assert.ErrorIs(t, err, httpapi.ErrNotFound)
}

// fakeCatalog serves n synthetic manga (the Berserk fixture with new ids and
// times, two per second) the way GET /manga pages them: updatedAtSince,
// order[updatedAt]=asc, offset+limit capped at window.
type fakeCatalog struct {
	t      *testing.T
	window int
	items  []json.RawMessage
	times  []time.Time
	mu     sync.Mutex
	asks   []string
	// served, when set, runs after each answer (to update manga mid-walk).
	served func(f *fakeCatalog, n int)
}

// touch gives item i a new updatedAt (and its JSON with it).
func (f *fakeCatalog) touch(i int, at time.Time) {
	var m map[string]any
	require.NoError(f.t, json.Unmarshal(f.items[i], &m))
	m["attributes"].(map[string]any)["updatedAt"] = at.Format(time.RFC3339)
	b, err := json.Marshal(m)
	require.NoError(f.t, err)
	f.items[i], f.times[i] = b, at
}

func newFakeCatalog(t *testing.T, n, window int, start time.Time) *fakeCatalog {
	var times []time.Time
	for i := 0; i < n; i++ {
		times = append(times, start.Add(time.Duration(i/2)*time.Second))
	}
	return newFakeCatalogAt(t, window, times)
}

// newFakeCatalogAt is a catalog of one manga per time, ids in that order.
func newFakeCatalogAt(t *testing.T, window int, times []time.Time) *fakeCatalog {
	f := &fakeCatalog{t: t, window: window}
	var tmpl map[string]any
	require.NoError(t, json.Unmarshal(fixtureManga(t, berserkID), &tmpl))
	for i, at := range times {
		attrs := map[string]any{}
		for k, v := range tmpl["attributes"].(map[string]any) {
			attrs[k] = v
		}
		attrs["updatedAt"] = at.Format(time.RFC3339)
		attrs["links"] = map[string]string{"mal": strconv.Itoa(1000 + i)}
		b, err := json.Marshal(map[string]any{
			"id": fmt.Sprintf("00000000-0000-4000-8000-%012d", i), "type": "manga", "attributes": attrs,
		})
		require.NoError(t, err)
		f.items = append(f.items, b)
		f.times = append(f.times, at)
	}
	return f
}

func (f *fakeCatalog) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	assert.Equal(f.t, "asc", q.Get("order[updatedAt]"))
	since, err := time.Parse("2006-01-02T15:04:05", q.Get("updatedAtSince"))
	require.NoError(f.t, err)
	f.mu.Lock()
	f.asks = append(f.asks, fmt.Sprintf("%s+%d", since.Format("15:04:05"), offset))
	f.mu.Unlock()
	if offset+limit > f.window {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"result":"error","errors":[{"detail":"offset + limit > window"}]}`))
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	// Ordered by updatedAt, as MangaDex does (ties in catalogue order).
	var idx []int
	for i, at := range f.times {
		if !at.Before(since) {
			idx = append(idx, i)
		}
	}
	sort.SliceStable(idx, func(a, b int) bool { return f.times[idx[a]].Before(f.times[idx[b]]) })
	page := []json.RawMessage{}
	for _, i := range idx[min(offset, len(idx)):min(offset+limit, len(idx))] {
		page = append(page, f.items[i])
	}
	_ = json.NewEncoder(w).Encode(collection{Data: page, Limit: limit, Offset: offset, Total: len(idx)})
	if f.served != nil {
		f.served(f, len(f.asks))
	}
}

func TestDiscoverRecordsPagesPastTheWindow(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	fc := newFakeCatalog(t, 23, 10, start)
	s := testSource(t, fc.ServeHTTP)
	s.PerPage, s.Window = 4, 10

	var ids []string
	since := start
	err := s.DiscoverRecords(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaWork, UpdatedSince: &since}, func(f catalog.Fetched) error {
		ids = append(ids, f.Record.Ref.SourceID)
		return nil
	})
	require.NoError(t, err)
	seen := map[string]bool{}
	for _, id := range ids {
		assert.False(t, seen[id], "%s handed on twice", id)
		seen[id] = true
	}
	assert.Len(t, seen, 23, "every manga, across windows")
	assert.True(t, sort.StringsAreSorted(ids))
	assert.Greater(t, len(fc.asks), 6)

	// A limit stops the walk.
	var n int
	err = s.DiscoverRecords(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaWork, UpdatedSince: &since, Limit: 5}, func(catalog.Fetched) error {
		n++
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 5, n)

	err = s.DiscoverRecords(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaWork}, func(catalog.Fetched) error { return nil })
	assert.Error(t, err, "needs updated-since")
}

// A window that ends part way through one updatedAt instant: three manga
// share T and the window holds only two of them. The next window starts at
// T and must still hand on the third (the ids already handed on at T were
// a copy, not the map the new window keeps adding to).
func TestDiscoverRecordsWindowEndsInsideAnInstant(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	at := t0.Add(5 * time.Second)
	fc := newFakeCatalogAt(t, 4, []time.Time{t0, t0.Add(time.Second), at, at, at})
	s := testSource(t, fc.ServeHTTP)
	s.PerPage, s.Window = 2, 4

	var ids []string
	err := s.DiscoverRecords(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaWork, UpdatedSince: &t0}, func(f catalog.Fetched) error {
		ids = append(ids, f.Record.Ref.SourceID)
		return nil
	})
	require.NoError(t, err)
	want := []string{}
	for i := 0; i < 5; i++ {
		want = append(want, fmt.Sprintf("00000000-0000-4000-8000-%012d", i))
	}
	assert.Equal(t, want, ids, "each once, the third at T included")
}

// A manga already handed on is updated during the walk: it moves to the end
// of the list. Offset paging would then skip the manga that slid into its
// place; paging by key does not.
func TestDiscoverRecordsSurvivesUpdatesMidWalk(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var times []time.Time
	for i := 0; i < 8; i++ {
		times = append(times, t0.Add(time.Duration(i)*time.Second))
	}
	fc := newFakeCatalogAt(t, 100, times)
	fc.served = func(f *fakeCatalog, n int) {
		if n == 1 {
			f.touch(0, t0.Add(time.Hour)) // the first manga is edited
		}
	}
	s := testSource(t, fc.ServeHTTP)
	s.PerPage, s.Window = 3, 100

	seen := map[string]bool{}
	err := s.DiscoverRecords(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaWork, UpdatedSince: &t0}, func(f catalog.Fetched) error {
		seen[f.Record.Ref.SourceID] = true
		return nil
	})
	require.NoError(t, err)
	for i := 0; i < 8; i++ {
		assert.True(t, seen[fmt.Sprintf("00000000-0000-4000-8000-%012d", i)], "manga %d handed on", i)
	}
}

// More manga share one instant than fit a page: the walk pages by offset
// within that instant, then moves on.
func TestDiscoverRecordsPagesWithinOneInstant(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	at := t0.Add(time.Second)
	fc := newFakeCatalogAt(t, 100, []time.Time{t0, at, at, at, at, at, at.Add(time.Second)})
	s := testSource(t, fc.ServeHTTP)
	s.PerPage, s.Window = 2, 100

	var ids []string
	err := s.DiscoverRecords(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaWork, UpdatedSince: &t0}, func(f catalog.Fetched) error {
		ids = append(ids, f.Record.Ref.SourceID)
		return nil
	})
	require.NoError(t, err)
	var want []string
	for i := 0; i < 7; i++ {
		want = append(want, fmt.Sprintf("00000000-0000-4000-8000-%012d", i))
	}
	assert.Equal(t, want, ids)
}

// MangaDex's PHP encoder writes an empty localised string as []. A title
// of [] (and altTitles and tag names of []) map; a manga that cannot map
// at all is handed on as failed, and the walk carries on past it.
func TestDiscoverRecordsToleratesPHPEmptyMaps(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	fc := newFakeCatalogAt(t, 100, []time.Time{t0, t0.Add(time.Second), t0.Add(2 * time.Second), t0.Add(3 * time.Second)})
	set := func(i int, edit func(attrs map[string]any)) {
		var m map[string]any
		require.NoError(t, json.Unmarshal(fc.items[i], &m))
		edit(m["attributes"].(map[string]any))
		b, err := json.Marshal(m)
		require.NoError(t, err)
		fc.items[i] = b
	}
	set(1, func(a map[string]any) {
		a["title"] = []any{}
		a["altTitles"] = []any{[]any{}, map[string]any{"en": "Alt"}}
		a["tags"] = []any{map[string]any{"id": "t1", "attributes": map[string]any{"name": []any{}}}}
	})
	set(2, func(a map[string]any) { a["title"] = "not a map" })
	s := testSource(t, fc.ServeHTTP)
	s.PerPage, s.Window = 10, 100

	var ok, failed []string
	err := s.DiscoverRecords(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaWork, UpdatedSince: &t0}, func(f catalog.Fetched) error {
		if f.Err != nil {
			failed = append(failed, f.Record.Ref.SourceID)
		} else {
			ok = append(ok, f.Record.Ref.SourceID)
		}
		return nil
	})
	require.NoError(t, err)
	id := func(i int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", i) }
	assert.Equal(t, []string{id(0), id(1), id(3)}, ok)
	assert.Equal(t, []string{id(2)}, failed)

	rec, err := MapManga(fc.items[1])
	require.NoError(t, err)
	assert.Equal(t, []catalog.Title{{Lang: "synonym", Text: "Alt"}}, rec.Titles)
	require.Len(t, rec.Tags, 1)
	assert.Empty(t, rec.Tags[0].Name)
}
