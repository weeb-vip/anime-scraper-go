//go:build integration

package dbtest

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/httpapi"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/mangadex"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/mangaupdates"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/source_record"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// muGone as a route answers MangaUpdates' 404 for a series it does not
// have (empty body); muJSON404 a 404 with a JSON body, which is not that.
const (
	muGone    = "@mangaupdates-gone"
	muJSON404 = "@json-404"
)

// fakeAPI serves recorded answers by path and counts the requests.
type fakeAPI struct {
	mu       sync.Mutex
	requests []string
}

func (f *fakeAPI) server(t *testing.T, routes map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.URL.Path)
		f.mu.Unlock()
		assert.Equal(t, httpapi.UserAgent, r.Header.Get("User-Agent"))
		file, ok := routes[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if file == muGone {
			// As observed 2026-12-13: 404, text/html, no content.
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if file == muJSON404 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"status":"exception","reason":"not found"}`))
			return
		}
		b, err := os.ReadFile(filepath.Join("..", "..", "catalog", file))
		require.NoError(t, err)
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (f *fakeAPI) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func testHTTPClient(c *httpapi.Client, url string) *httpapi.Client {
	c.BaseURL = url
	c.Unlimited()
	c.SetClock(time.Now, func(context.Context, time.Duration) error { return nil })
	return c
}

func TestExternalIDSourceIDsLeastRecentlyTriedFirst(t *testing.T) {
	resetCatalog(t)
	ids := external_id.NewExternalIDRepository(database)
	records := source_record.NewSourceRecordRepository(database)
	works := newWorkService()
	w, err := works.Create(ctx(), &work.Work{TitleEn: ptr("Live")})
	require.NoError(t, err)
	gone, err := works.Create(ctx(), &work.Work{TitleEn: ptr("Deleted later")})
	require.NoError(t, err)
	media := w.ID
	for _, id := range []string{"30", "10", "20", "40"} {
		_, err := ids.Insert(ctx(), &external_id.ExternalID{MediaKind: "work", Source: "mangaupdates", SourceID: id, MediaID: media})
		require.NoError(t, err)
	}
	_, err = ids.Insert(ctx(), &external_id.ExternalID{MediaKind: "work", Source: "mangaupdates", SourceID: "50", MediaID: gone.ID})
	require.NoError(t, err)
	_, err = ids.Insert(ctx(), &external_id.ExternalID{MediaKind: "work", Source: "mangadex", SourceID: "x", MediaID: media})
	require.NoError(t, err)
	_, err = ids.Insert(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "mangaupdates", SourceID: "99", MediaID: media})
	require.NoError(t, err)
	// A stored record does not count as a try: "10" was fetched long ago
	// and has been unchanged since (unchanged records are not saved again).
	require.NoError(t, records.Upsert(ctx(), &source_record.SourceRecord{MediaKind: "work", Source: "mangaupdates", SourceID: "10", Payload: `{}`, Record: `{}`, Hash: "h"}))
	for _, id := range []string{"20", "10"} {
		tick()
		require.NoError(t, ids.Touch(ctx(), "work", "mangaupdates", id, true))
	}
	// A retired row is not synced; nor is one whose work was deleted.
	require.NoError(t, ids.Retire(ctx(), "work", "mangaupdates", "40"))
	require.NoError(t, database.DB.Exec(`DELETE FROM work WHERE id = ?`, gone.ID).Error)

	got, err := ids.SourceIDs(ctx(), "work", "mangaupdates", 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"30", "20", "10"}, got, "never tried, then least recently tried; no retired row, no deleted work")
	got, err = ids.SourceIDs(ctx(), "work", "mangaupdates", 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"30", "20"}, got)

	// Gone answers count in a row; a fetch resets them.
	n, err := ids.MarkGone(ctx(), "work", "mangaupdates", "30")
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	n, err = ids.MarkGone(ctx(), "work", "mangaupdates", "30")
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	require.NoError(t, ids.Touch(ctx(), "work", "mangaupdates", "30", true))
	row, err := ids.Find(ctx(), "work", "mangaupdates", "30")
	require.NoError(t, err)
	assert.Zero(t, row.GoneCount)
	assert.Nil(t, row.GoneAt)
	n, err = ids.MarkGone(ctx(), "work", "mangaupdates", "nope")
	require.NoError(t, err)
	assert.Zero(t, n)

	// Rekey moves a row to a merged id, unless that id has a row.
	moved, err := ids.Rekey(ctx(), "work", "mangaupdates", "30", "31")
	require.NoError(t, err)
	assert.True(t, moved)
	moved, err = ids.Rekey(ctx(), "work", "mangaupdates", "31", "20")
	require.NoError(t, err)
	assert.False(t, moved)

	// A retired row blocks the id from being linked again.
	inserted, err := ids.Insert(ctx(), &external_id.ExternalID{MediaKind: "work", Source: "mangaupdates", SourceID: "40", MediaID: media})
	require.NoError(t, err)
	assert.False(t, inserted)

	deleted, err := ids.Delete(ctx(), "work", "mangaupdates", "31")
	require.NoError(t, err)
	assert.True(t, deleted)
	require.NoError(t, ids.Touch(ctx(), "work", "mangaupdates", "nope", false), "touching a missing row is a no-op")
}

// sync mangaupdates --limit 1, run after run: unchanged series and one that
// cannot be fetched rotate through the crosswalk; one MangaUpdates answers
// 404 for is retired.
func TestMangaUpdatesSyncRotatesAndRetires(t *testing.T) {
	resetCatalog(t)
	works := newWorkService()
	data := newCatalogData()
	var logs bytes.Buffer
	log := logger.New(logger.LevelInfo, &logs)
	pipeline := catalog.NewPipeline(data, &catalog.ServiceMedia{Anime: newAnimeService(), Works: works, Links: links.NewLinkService(linkrepo.NewMyanimelistLinkRepository(database))}, nil, log)
	pipeline.Tx = catalog.TxOn(database)
	link := func(title, muID string) string {
		w, err := works.Create(ctx(), &work.Work{TitleEn: ptr(title)})
		require.NoError(t, err)
		_, err = data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "work", Source: "mangaupdates", SourceID: muID, MediaID: w.ID, MatchedBy: "crossref"})
		require.NoError(t, err)
		return w.ID
	}
	link("One Piece", "55099564912")
	link("Other", "19001585632")
	goneWork := link("Gone", "33333333333")
	link("JSON 404", "44444444444")

	api := &fakeAPI{}
	srv := api.server(t, map[string]string{
		"/v1/series/55099564912": "mangaupdates/testdata/series_55099564912.json",
		"/v1/series/19001585632": "mangaupdates/testdata/series_19001585632.json",
		"/v1/series/33333333333": muGone,
		"/v1/series/44444444444": muJSON404,
	})
	src := mangaupdates.NewSource(testHTTPClient(mangaupdates.NewClient(0, log), srv.URL+"/v1"),
		func(ctx context.Context, limit int) ([]string, error) {
			return data.SourceIDs(ctx, string(taxonomy.MediaWork), taxonomy.SourceMangaUpdate, limit)
		})
	all := catalog.SyncOptions{Query: catalog.DiscoverQuery{Kind: taxonomy.MediaWork}}
	sum, err := pipeline.Syncer(src).Run(ctx(), all)
	require.NoError(t, err)
	assert.Equal(t, 1, sum.Failed, "the JSON 404 failed; the first gone answer did not")
	assert.Equal(t, int64(1), rawInt(t, `SELECT gone_count FROM external_id WHERE source_id = '33333333333' AND retired_at IS NULL`), "one gone answer keeps the row")
	_, err = pipeline.Syncer(src).Run(ctx(), all)
	require.NoError(t, err)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM external_id WHERE source_id = '33333333333' AND retired_at IS NOT NULL`), "retired on the second, and kept as a marker")
	assert.Contains(t, logs.String(), "Retired mangaupdates:work:33333333333 from work "+goneWork)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM external_id WHERE source_id = '44444444444'`), "a 404 with a body is a failed try, not gone")

	// Now everything is unchanged: --limit 1 still walks on.
	api.mu.Lock()
	api.requests = nil
	api.mu.Unlock()
	one := all
	one.Query.Limit = 1
	for i := 0; i < 4; i++ {
		tick()
		_, err := pipeline.Syncer(src).Run(ctx(), one)
		require.NoError(t, err)
	}
	// The failing one takes its turn and goes to the back like the others.
	assert.Equal(t, []string{"/v1/series/19001585632", "/v1/series/44444444444", "/v1/series/55099564912", "/v1/series/19001585632"}, api.requests)
}

// MangaDex ties One Piece (MAL 13, ours) to MangaUpdates 55099564912;
// Berserk (MAL 2) is not ours and is skipped. MangaUpdates then sets the
// work's volumes and status.
func TestMangaDexCrosswalkThenMangaUpdatesEndToEnd(t *testing.T) {
	resetCatalog(t)
	works := newWorkService()
	linkSvc := links.NewLinkService(linkrepo.NewMyanimelistLinkRepository(database))
	data := newCatalogData()
	tagger := &recordingTagger{}
	log := logger.New(logger.LevelError, io.Discard)
	pipeline := catalog.NewPipeline(data, &catalog.ServiceMedia{Anime: newAnimeService(), Works: works, Links: linkSvc}, tagger, log)

	// One Piece as the MAL scraper stored it (ongoing: no counts).
	op, err := works.Create(ctx(), &work.Work{TitleEn: ptr("One Piece"), MalID: ptr(13), Status: ptr("Publishing"), Chapters: ptr(0)})
	require.NoError(t, err)

	mdAPI := &fakeAPI{}
	md := mdAPI.server(t, map[string]string{"/manga": "mangadex/testdata/manga_list_2_13.json"})
	mdSrc := mangadex.NewSource(testHTTPClient(mangadex.NewClient(0, log), md.URL))
	mdOpts := catalog.SyncOptions{
		Query: catalog.DiscoverQuery{Kind: taxonomy.MediaWork},
		IDs:   []string{"801513ba-a712-498c-8f57-cae55b38cc92", "a1c7c817-4e59-43b7-9365-09675a149a6f"},
	}

	// Dry run: nothing written.
	dry := mdOpts
	dry.DryRun = true
	sum, err := pipeline.Syncer(mdSrc).Run(ctx(), dry)
	require.NoError(t, err)
	assert.Equal(t, catalog.Summary{Seen: 2, Matched: 1, Unmatched: 1}, sum)
	assert.Zero(t, rawInt(t, `SELECT count(*) FROM external_id`))

	sum, err = pipeline.Syncer(mdSrc).Run(ctx(), mdOpts)
	require.NoError(t, err)
	assert.Equal(t, catalog.Summary{Seen: 2, Matched: 1, Unmatched: 1}, sum)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM work`), "Berserk is not created")

	type ext struct{ Source, SourceID, MediaID, MatchedBy string }
	var exts []ext
	require.NoError(t, database.DB.Raw(`SELECT source, source_id, media_id::text AS media_id, matched_by FROM external_id ORDER BY source, source_id`).Scan(&exts).Error)
	assert.Equal(t, []ext{
		{"mangadex", "a1c7c817-4e59-43b7-9365-09675a149a6f", op.ID, "source"},
		{"mangaupdates", "55099564912", op.ID, "crossref"},
		{"myanimelist", "13", op.ID, "crossref"},
	}, exts)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM source_record WHERE source = 'mangadex'`), "only ours is stored")
	assert.Equal(t, []string{"work/" + op.ID + "/mangadex/8"}, tagger.calls)
	assert.Zero(t, rawInt(t, `SELECT count(*) FROM field_provenance WHERE source = 'mangadex'`), "MangaDex wins no field")

	// MangaUpdates: discovery is the crosswalk.
	muAPI := &fakeAPI{}
	mu := muAPI.server(t, map[string]string{"/v1/series/55099564912": "mangaupdates/testdata/series_55099564912.json"})
	muSrc := mangaupdates.NewSource(testHTTPClient(mangaupdates.NewClient(0, log), mu.URL+"/v1"),
		func(ctx context.Context, limit int) ([]string, error) {
			return data.SourceIDs(ctx, string(taxonomy.MediaWork), taxonomy.SourceMangaUpdate, limit)
		})
	muOpts := catalog.SyncOptions{Query: catalog.DiscoverQuery{Kind: taxonomy.MediaWork}}
	tagger.calls = nil
	sum, err = pipeline.Syncer(muSrc).Run(ctx(), muOpts)
	require.NoError(t, err)
	assert.Equal(t, catalog.Summary{Seen: 1, Matched: 1, Changed: 1}, sum)

	got, err := works.FindByID(ctx(), op.ID)
	require.NoError(t, err)
	assert.Equal(t, 116, *got.Volumes)
	assert.Equal(t, "Publishing", *got.Status)
	assert.Equal(t, "One Piece", *got.TitleEn, "MangaUpdates is not first for titles")
	assert.Equal(t, "mangaupdates", *rawString(t, `SELECT source FROM field_provenance WHERE media_id = ? AND field = 'volumes'`, op.ID))
	assert.Equal(t, "mangaupdates", *rawString(t, `SELECT source FROM field_provenance WHERE media_id = ? AND field = 'status'`, op.ID))
	assert.Equal(t, []string{"work/" + op.ID + "/mangaupdates/6"}, tagger.calls)
	assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM source_record WHERE source = 'mangaupdates' AND payload->'rank' IS NOT NULL`))

	// Again: unchanged.
	sum, err = pipeline.Syncer(muSrc).Run(ctx(), muOpts)
	require.NoError(t, err)
	assert.Equal(t, catalog.Summary{Seen: 1, Unchanged: 1}, sum)

	// A series nobody crosswalked: fetched, not ours, nothing written.
	sum, err = pipeline.Syncer(muSrc).Run(ctx(), catalog.SyncOptions{Query: muOpts.Query, IDs: []string{"55099564912"}})
	require.NoError(t, err)
	assert.Equal(t, catalog.Summary{Seen: 1, Unchanged: 1}, sum)
	resetCatalog(t)
	_, err = works.Create(ctx(), &work.Work{TitleEn: ptr("One Piece"), MalID: ptr(13)})
	require.NoError(t, err)
	sum, err = pipeline.Syncer(muSrc).Run(ctx(), catalog.SyncOptions{Query: muOpts.Query, IDs: []string{"55099564912"}})
	require.NoError(t, err)
	assert.Equal(t, catalog.Summary{Seen: 1, Unmatched: 1}, sum, "same title, no crosswalk: never matched by title")
	assert.Zero(t, rawInt(t, `SELECT count(*) FROM external_id`))
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM work`))

	assert.Equal(t, 2, mdAPI.count(), "one batched request per MangaDex run")
	assert.Equal(t, 4, muAPI.count())
}
