//go:build integration

package dbtest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/anilist"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work_character_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/rowsql"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	animeservice "github.com/weeb-vip/anime-scraper-go/internal/services/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
	"github.com/weeb-vip/anime-scraper-go/internal/services/scrape_record"
	workservice "github.com/weeb-vip/anime-scraper-go/internal/services/work"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

const fmabMalURL = "https://myanimelist.net/anime/5114/Fullmetal_Alchemist__Brotherhood"

// fixtureLoader serves the parse package's recorded MAL pages by URL.
type fixtureLoader struct {
	t     *testing.T
	pages map[string]string
}

func (l *fixtureLoader) Load(_ context.Context, url string, _ fetch.Options) (*fetch.Page, error) {
	name, ok := l.pages[url]
	require.True(l.t, ok, "no fixture for %s", url)
	raw, err := os.ReadFile(filepath.Join("..", "..", "sources", "myanimelist", "parse", "testdata", name))
	require.NoError(l.t, err)
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(raw))
	require.NoError(l.t, err)
	return &fetch.Page{URL: url, Doc: doc}, nil
}

type nopQueue struct{}

func (nopQueue) Queue(context.Context, progress.Data) {}

type malHarness struct {
	anime   animeservice.AnimeServiceImpl
	works   workservice.WorkServiceImpl
	links   links.LinkServiceImpl
	data    catalog.Data
	deps    *myanimelist.Deps
	scope   *progress.ItemScope
	logs    *bytes.Buffer
	catalog *catalog.Pipeline
}

func newMALHarness(t *testing.T, pages map[string]string) *malHarness {
	t.Helper()
	h := &malHarness{
		anime: newAnimeService(),
		works: newWorkService(),
		links: links.NewLinkService(linkrepo.NewMyanimelistLinkRepository(database)),
		data:  newCatalogData(),
		logs:  &bytes.Buffer{},
		scope: &progress.ItemScope{ID: "item"},
	}
	log := logger.New(logger.LevelDebug, h.logs)
	media := &catalog.ServiceMedia{Anime: h.anime, Works: h.works, Links: h.links}
	h.catalog = catalog.NewPipeline(h.data, media, nil, logger.New(logger.LevelError, io.Discard))
	h.catalog.Tx = catalogTx()
	merge := catalog.NewScrapeMerge(h.data, media, log.Named("CatalogMerge"))
	merge.Tx = catalogTx()
	h.deps = &myanimelist.Deps{
		Loader:    &fixtureLoader{t: t, pages: pages},
		Queue:     nopQueue{},
		Anime:     h.anime,
		Works:     h.works,
		Links:     h.links,
		Records:   scrape_record.NewScrapeRecordService(filepath.Join(t.TempDir(), "scrape_record.txt")),
		Log:       log,
		DataTypes: myanimelist.NewDataTypes([]string{myanimelist.DataMain}),
		Catalog:   merge,
	}
	return h
}

func (h *malHarness) scrapeAnime(t *testing.T, url string) {
	t.Helper()
	c := progress.WithScope(context.Background(), h.scope)
	require.NoError(t, myanimelist.NewAnimePageScraper(h.deps).Handle(c, progress.Data{"url": url}))
	assert.Empty(t, h.scope.Warnings(), "item would be partial:\n%s", h.logs.String())
}

func provenance(t *testing.T, data catalog.Data, kind, id string) map[string]string {
	t.Helper()
	rows, err := data.Provenance(ctx(), kind, id)
	require.NoError(t, err)
	out := map[string]string{}
	for _, p := range rows {
		out[p.Field] = p.Source
	}
	return out
}

// An AniList sync creates FMA:B; the MAL scrape that follows finds the same
// row by the MAL id AniList recorded, writes its own columns, and leaves the
// ones AniList owns (and the one an admin locked) alone.
func TestMALScrapeAfterAniListSync(t *testing.T) {
	resetCatalog(t)
	h := newMALHarness(t, map[string]string{fmabMalURL: "anime-5114-fmab.html"})

	srv, _ := fakeAniList(t)
	client := anilist.NewClient(anilist.MaxPerMinute, logger.New(logger.LevelError, io.Discard))
	client.Endpoint = srv.URL
	_, err := h.catalog.Syncer(anilist.NewSource(client)).Run(ctx(), catalog.SyncOptions{
		Query: catalog.DiscoverQuery{Kind: taxonomy.MediaAnime}, IDs: []string{"5114", "21"},
	})
	require.NoError(t, err)
	var id string
	require.NoError(t, database.DB.Raw(`SELECT media_id::text FROM external_id WHERE source = 'anilist' AND source_id = '5114'`).Row().Scan(&id))
	before, err := h.anime.FindByID(ctx(), id)
	require.NoError(t, err)
	require.NoError(t, h.data.LockField(ctx(), "anime", id, "status", "admin", true))
	require.NoError(t, h.anime.UpdateFields(ctx(), id, map[string]any{"status": "Admin status"}))

	h.scrapeAnime(t, fmabMalURL)

	assert.Equal(t, int64(2), rawInt(t, `SELECT count(*) FROM anime`), "no duplicate")
	after, err := h.anime.FindByID(ctx(), id)
	require.NoError(t, err)
	assert.Equal(t, *before.Synopsis, *after.Synopsis, "AniList's synopsis stays")
	assert.Equal(t, *before.TitleJp, *after.TitleJp, "AniList's native title stays")
	assert.Equal(t, *before.ImageURL, *after.ImageURL, "AniList's larger cover stays")
	assert.Equal(t, "Admin status", *after.Status, "locked")
	assert.Equal(t, 2, *after.Ranking, "MAL-only columns are written")
	assert.Equal(t, "9.11", *after.Rating)
	assert.Equal(t, 64, *after.Episodes)
	assert.Equal(t, "24 min. per ep.", *after.Duration)

	prov := provenance(t, h.data, "anime", id)
	assert.Equal(t, "anilist", prov["synopsis"])
	assert.Equal(t, "anilist", prov["title_jp"])
	assert.True(t, rawInt(t, `SELECT count(*) FROM field_provenance WHERE media_id = ? AND field = 'status' AND locked`, id) == 1, "still locked")
	assert.Equal(t, "myanimelist", prov["episodes"])
	assert.Equal(t, "myanimelist", prov["duration"])

	r, err := h.links.Resolve(ctx(), fmabMalURL)
	require.NoError(t, err)
	assert.Equal(t, id, r.RecordID, "the MAL link now points at AniList's row")
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM source_record WHERE source = 'myanimelist' AND source_id = '5114' AND record->>'URL' = ?`, fmabMalURL))
	assert.Equal(t, "crossref", *rawString(t, `SELECT matched_by FROM external_id WHERE source = 'myanimelist' AND source_id = '5114'`),
		"AniList's crossref row is kept, not repointed")

	// A second AniList sync sees MAL's stored record and changes nothing MAL
	// now owns.
	require.NoError(t, database.DB.Exec(`UPDATE source_record SET hash = 'x' WHERE source = 'anilist'`).Error)
	_, err = h.catalog.Syncer(anilist.NewSource(client)).Run(ctx(), catalog.SyncOptions{
		Query: catalog.DiscoverQuery{Kind: taxonomy.MediaAnime}, IDs: []string{"5114"},
	})
	require.NoError(t, err)
	again, err := h.anime.FindByID(ctx(), id)
	require.NoError(t, err)
	assert.Equal(t, "24 min. per ep.", *again.Duration)
	assert.Equal(t, 64, *again.Episodes)
	assert.Equal(t, "myanimelist", provenance(t, h.data, "anime", id)["episodes"])
}

// A title nobody has: a new row, its MAL external_id, MAL provenance and
// MAL's source_record.
func TestMALScrapeBrandNewTitle(t *testing.T) {
	resetCatalog(t)
	h := newMALHarness(t, map[string]string{fmabMalURL: "anime-5114-fmab.html"})
	h.scrapeAnime(t, fmabMalURL)

	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime`))
	var id string
	require.NoError(t, database.DB.Raw(`SELECT id::text FROM anime`).Row().Scan(&id))
	e, err := h.data.FindExternalID(ctx(), "anime", "myanimelist", "5114")
	require.NoError(t, err)
	require.NotNil(t, e)
	assert.Equal(t, id, e.MediaID)
	assert.Equal(t, external_id.MatchedSource, e.MatchedBy)
	assert.Equal(t, fmabMalURL, *e.URL)
	a, err := h.anime.FindByID(ctx(), id)
	require.NoError(t, err)
	assert.Equal(t, 5114, *a.MalID)
	assert.Equal(t, "Fullmetal Alchemist: Brotherhood", *a.TitleEn)
	prov := provenance(t, h.data, "anime", id)
	for _, col := range []string{"title_en", "title_jp", "synopsis", "status", "start_date", "end_date", "episodes", "duration", "image_url"} {
		assert.Equal(t, "myanimelist", prov[col], col)
	}
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM source_record WHERE source = 'myanimelist'`))

	// Scraped again: same row, nothing new.
	h.scrapeAnime(t, fmabMalURL)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime`))
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM external_id`))
}

func TestUpsertFromMyAnimeListMatchesByID(t *testing.T) {
	resetCatalog(t)
	svc := newAnimeService()
	linkSvc := links.NewLinkService(linkrepo.NewMyanimelistLinkRepository(database))
	ids := external_id.NewExternalIDRepository(database)
	repo := anime.NewAnimeRepository(database)
	insert := func(a *anime.Anime) string {
		t.Helper()
		row, err := repo.Insert(ctx(), a)
		require.NoError(t, err)
		return row.ID
	}
	scrape := func(url, titleEn string, skip []string) *animeservice.MalUpsert {
		t.Helper()
		res, err := svc.UpsertFromMyAnimeList(ctx(), &anime.Anime{TitleEn: ptr(titleEn), Ranking: ptr(7)}, url, titleEn, skip)
		require.NoError(t, err)
		return res
	}

	t.Run("external_id first, even with a title match elsewhere", func(t *testing.T) {
		catalogRow := insert(&anime.Anime{TitleEn: ptr("ONE PIECE")})
		_, err := ids.Insert(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "21", MediaID: catalogRow, MatchedBy: "crossref"})
		require.NoError(t, err)
		insert(&anime.Anime{TitleEn: ptr("One Piece")}) // a legacy row sharing MAL's title

		res := scrape("https://myanimelist.net/anime/21/One_Piece", "One Piece", []string{"title_en"})
		assert.Equal(t, catalogRow, res.Anime.ID)
		assert.Equal(t, animeservice.MatchedByExternalID, res.MatchedBy)
		assert.False(t, res.Created)
		assert.Equal(t, "ONE PIECE", *res.Anime.TitleEn, "skipped on update")
		assert.Equal(t, 7, *res.Anime.Ranking)
		r, err := linkSvc.Resolve(ctx(), "https://myanimelist.net/anime/21/One_Piece")
		require.NoError(t, err)
		assert.Equal(t, catalogRow, r.RecordID)
	})

	t.Run("legacy row by link", func(t *testing.T) {
		legacy := insert(&anime.Anime{TitleEn: ptr("Legacy")})
		_, err := linkSvc.Record(ctx(), linkrepo.UpsertInput{Name: "Legacy", Link: "https://myanimelist.net/anime/7/Legacy", Type: linkrepo.RecordAnime, AnimeID: legacy})
		require.NoError(t, err)
		res := scrape("https://myanimelist.net/anime/7/Legacy", "Legacy (renamed)", nil)
		assert.Equal(t, legacy, res.Anime.ID)
		assert.Equal(t, animeservice.MatchedByLink, res.MatchedBy)
		assert.Equal(t, "Legacy (renamed)", *res.Anime.TitleEn)
		assert.Equal(t, 7, *res.Anime.MalID)
	})

	t.Run("a link for the same MAL id without the slug", func(t *testing.T) {
		row := insert(&anime.Anime{TitleEn: ptr("Slugless")})
		_, err := linkSvc.Record(ctx(), linkrepo.UpsertInput{Name: "Slugless", Link: "https://myanimelist.net/anime/77", Type: linkrepo.RecordAnime, AnimeID: row})
		require.NoError(t, err)
		res := scrape("https://myanimelist.net/anime/77/Slugless", "Slugless", nil)
		assert.Equal(t, row, res.Anime.ID)
		assert.Equal(t, animeservice.MatchedByLink, res.MatchedBy)
	})

	t.Run("mal_id", func(t *testing.T) {
		row := insert(&anime.Anime{TitleEn: ptr("By MAL id"), MalID: ptr(10)})
		res := scrape("https://myanimelist.net/anime/10/X", "Another name", nil)
		assert.Equal(t, row, res.Anime.ID)
		assert.Equal(t, animeservice.MatchedByMalID, res.MatchedBy)
	})

	t.Run("legacy row by title when nothing identifies it", func(t *testing.T) {
		legacy := insert(&anime.Anime{TitleEn: ptr("Old Title")})
		res := scrape("https://myanimelist.net/anime/8/Old_Title", "Old Title", nil)
		assert.Equal(t, legacy, res.Anime.ID)
		assert.Equal(t, animeservice.MatchedByTitle, res.MatchedBy)
		assert.Equal(t, 8, *res.Anime.MalID)
	})

	t.Run("never by title onto a row another id claims", func(t *testing.T) {
		remake := insert(&anime.Anime{TitleEn: ptr("Same Name"), MalID: ptr(100)})
		aniListOnly := insert(&anime.Anime{TitleEn: ptr("Frieren")})
		_, err := ids.Insert(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "anilist", SourceID: "154587", MediaID: aniListOnly})
		require.NoError(t, err)
		linked := insert(&anime.Anime{TitleEn: ptr("Linked Name")})
		_, err = linkSvc.Record(ctx(), linkrepo.UpsertInput{Name: "Linked Name", Link: "https://myanimelist.net/anime/300", Type: linkrepo.RecordAnime, AnimeID: linked})
		require.NoError(t, err)

		for url, title := range map[string]string{
			"https://myanimelist.net/anime/101/Same_Name":   "Same Name",
			"https://myanimelist.net/anime/52991/Frieren":   "Frieren",
			"https://myanimelist.net/anime/301/Linked_Name": "Linked Name",
		} {
			res := scrape(url, title, nil)
			assert.True(t, res.Created, url)
			assert.NotContains(t, []string{remake, aniListOnly, linked}, res.Anime.ID, url)
		}
	})

	t.Run("external_id and link disagree: external_id wins, link follows, converges", func(t *testing.T) {
		x := insert(&anime.Anime{TitleEn: ptr("X")})
		y := insert(&anime.Anime{TitleEn: ptr("Y")})
		_, err := ids.Insert(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "9", MediaID: x})
		require.NoError(t, err)
		_, err = linkSvc.Record(ctx(), linkrepo.UpsertInput{Name: "Y", Link: "https://myanimelist.net/anime/9/Y", Type: linkrepo.RecordAnime, AnimeID: y})
		require.NoError(t, err)
		res := scrape("https://myanimelist.net/anime/9/Y", "Y", nil)
		assert.Equal(t, x, res.Anime.ID)
		assert.Equal(t, y, res.RepointedFrom, "names the other row")
		r, err := linkSvc.Resolve(ctx(), "https://myanimelist.net/anime/9/Y")
		require.NoError(t, err)
		assert.Equal(t, x, r.RecordID, "repointed")

		again := scrape("https://myanimelist.net/anime/9/Y", "Y", nil)
		assert.Equal(t, x, again.Anime.ID)
		assert.Empty(t, again.RepointedFrom, "nothing left to resolve")
	})

	t.Run("legacy link ids that are not uuids", func(t *testing.T) {
		row := insert(&anime.Anime{TitleEn: ptr("Legacy ids")})
		// record_id from an old scheme, anime_id the real row: anime_id is
		// used, as the old code did.
		require.NoError(t, database.DB.Exec(`INSERT INTO myanimelist_link (type, name, link, anime_id, record_id)
			VALUES ('anime', 'Legacy ids', 'https://myanimelist.net/anime/600/Legacy', ?, '12345')`, row).Error)
		res := scrape("https://myanimelist.net/anime/600/Legacy", "Legacy ids", nil)
		assert.Equal(t, row, res.Anime.ID)
		assert.Equal(t, animeservice.MatchedByLink, res.MatchedBy)
		// The bad record_id is rewritten, so the manga side (which reads
		// record_id) resolves the link too.
		r, err := linkSvc.Resolve(ctx(), "https://myanimelist.net/anime/600/Legacy")
		require.NoError(t, err)
		assert.Equal(t, row, r.RecordID)
		assert.Empty(t, res.RepointedFrom, "same row: not a repoint")

		// An empty record_id is repaired the same way.
		empty := insert(&anime.Anime{TitleEn: ptr("Empty record id")})
		require.NoError(t, database.DB.Exec(`INSERT INTO myanimelist_link (type, name, link, anime_id, record_id)
			VALUES ('anime', 'Empty record id', 'https://myanimelist.net/anime/602/Empty', ?, '')`, empty).Error)
		res = scrape("https://myanimelist.net/anime/602/Empty", "Empty record id", nil)
		assert.Equal(t, empty, res.Anime.ID)
		r, err = linkSvc.Resolve(ctx(), "https://myanimelist.net/anime/602/Empty")
		require.NoError(t, err)
		assert.Equal(t, empty, r.RecordID)

		// record_id right but anime_id stale (another row): anime_id is
		// rewritten too.
		right := insert(&anime.Anime{TitleEn: ptr("Stale anime id")})
		stale := insert(&anime.Anime{TitleEn: ptr("Stale anime id (old)")})
		require.NoError(t, database.DB.Exec(`INSERT INTO myanimelist_link (type, name, link, anime_id, record_id)
			VALUES ('anime', 'Stale anime id', 'https://myanimelist.net/anime/603/Stale', ?, ?)`, stale, right).Error)
		res = scrape("https://myanimelist.net/anime/603/Stale", "Stale anime id", nil)
		assert.Equal(t, right, res.Anime.ID)
		assert.Equal(t, right, *rawString(t, `SELECT anime_id FROM myanimelist_link WHERE link = 'https://myanimelist.net/anime/603/Stale'`))

		// Neither is a uuid: no row, and no failure.
		require.NoError(t, database.DB.Exec(`INSERT INTO myanimelist_link (type, name, link, anime_id, record_id)
			VALUES ('anime', 'Junk ids', 'https://myanimelist.net/anime/601', 'junk', 'abc')`).Error)
		res = scrape("https://myanimelist.net/anime/601/Junk", "Junk ids brand new", nil)
		assert.True(t, res.Created)
		res = scrape("https://myanimelist.net/anime/601", "Junk ids brand new", nil)
		assert.False(t, res.Created, "the slugless link is recorded by URL and now resolves")
	})

	t.Run("never rewrites another title's link that shares the name", func(t *testing.T) {
		old := insert(&anime.Anime{TitleEn: ptr("Fruits Basket"), MalID: ptr(120)})
		_, err := linkSvc.Record(ctx(), linkrepo.UpsertInput{Name: "Fruits Basket", Link: "https://myanimelist.net/anime/120/Fruits_Basket", Type: linkrepo.RecordAnime, AnimeID: old})
		require.NoError(t, err)
		res := scrape("https://myanimelist.net/anime/38680/Fruits_Basket_1st_Season", "Fruits Basket", nil)
		assert.NotEqual(t, old, res.Anime.ID)
		r, err := linkSvc.Resolve(ctx(), "https://myanimelist.net/anime/120/Fruits_Basket")
		require.NoError(t, err)
		require.NotNil(t, r, "the 2001 link is still there")
		assert.Equal(t, old, r.RecordID)
		r, err = linkSvc.Resolve(ctx(), "https://myanimelist.net/anime/38680/Fruits_Basket_1st_Season")
		require.NoError(t, err)
		assert.Equal(t, res.Anime.ID, r.RecordID)
	})

	t.Run("a link naming a deleted row re-inserts it", func(t *testing.T) {
		gone := uuid.NewString()
		_, err := linkSvc.Record(ctx(), linkrepo.UpsertInput{Name: "Gone", Link: "https://myanimelist.net/anime/400/Gone", Type: linkrepo.RecordAnime, AnimeID: gone})
		require.NoError(t, err)
		res := scrape("https://myanimelist.net/anime/400/Gone", "Gone", []string{"title_en"})
		assert.Equal(t, gone, res.Anime.ID)
		assert.True(t, res.Created)
		assert.Equal(t, "Gone", *res.Anime.TitleEn, "a new row gets every column")
	})

	t.Run("brand new", func(t *testing.T) {
		n := rawInt(t, `SELECT count(*) FROM anime`)
		res := scrape("https://myanimelist.net/anime/500/Brand_New", "Brand New", []string{"title_en"})
		assert.True(t, res.Created)
		assert.Equal(t, animeservice.MatchedByNone, res.MatchedBy)
		assert.Equal(t, "Brand New", *res.Anime.TitleEn)
		assert.Equal(t, n+1, rawInt(t, `SELECT count(*) FROM anime`))
	})
}

func TestWorkUpsertFromMyAnimeListMatchesByID(t *testing.T) {
	resetCatalog(t)
	svc := newWorkService()
	repo := work.NewWorkRepository(database)
	ids := external_id.NewExternalIDRepository(database)
	linkSvc := links.NewLinkService(linkrepo.NewMyanimelistLinkRepository(database))
	insert := func(w *work.Work) string {
		t.Helper()
		row, err := repo.Insert(ctx(), w)
		require.NoError(t, err)
		return row.ID
	}
	scrape := func(malID int, url, title string, skip []string) *workservice.WorkUpsert {
		t.Helper()
		res, err := svc.UpsertFromMyAnimeList(ctx(), &work.Work{MalID: ptr(malID), TitleEn: ptr(title), Ranking: ptr(3)}, url, skip)
		require.NoError(t, err)
		return res
	}

	// AniList created this work without a mal_id but recorded MAL's id.
	aniList := insert(&work.Work{TitleEn: ptr("Berserk (AniList)")})
	_, err := ids.Insert(ctx(), &external_id.ExternalID{MediaKind: "work", Source: "myanimelist", SourceID: "2", MediaID: aniList, MatchedBy: "crossref"})
	require.NoError(t, err)
	res := scrape(2, "https://myanimelist.net/manga/2/Berserk", "Berserk", []string{"title_en"})
	assert.Equal(t, aniList, res.Work.ID)
	assert.Equal(t, workservice.MatchedByExternalID, res.MatchedBy)
	assert.Equal(t, "Berserk (AniList)", *res.Work.TitleEn, "skipped on update")
	assert.Equal(t, 3, *res.Work.Ranking)
	assert.Equal(t, 2, *res.Work.MalID)

	linked := insert(&work.Work{TitleEn: ptr("Linked")})
	_, err = linkSvc.Record(ctx(), linkrepo.UpsertInput{Name: "Linked", Link: "https://myanimelist.net/manga/5/Linked", Type: linkrepo.RecordManga, RecordID: linked})
	require.NoError(t, err)
	res = scrape(5, "https://myanimelist.net/manga/5/Linked", "Linked", nil)
	assert.Equal(t, linked, res.Work.ID)
	assert.Equal(t, workservice.MatchedByLink, res.MatchedBy)

	byMal := insert(&work.Work{TitleEn: ptr("By mal"), MalID: ptr(6)})
	res = scrape(6, "https://myanimelist.net/manga/6/X", "X", nil)
	assert.Equal(t, byMal, res.Work.ID)
	assert.Equal(t, workservice.MatchedByMalID, res.MatchedBy)

	res = scrape(7, "https://myanimelist.net/manga/7/New", "Berserk (AniList)", []string{"title_en"})
	assert.True(t, res.Created, "works are never matched by title")
	assert.Equal(t, "Berserk (AniList)", *res.Work.TitleEn)
	assert.Equal(t, int64(4), rawInt(t, `SELECT count(*) FROM work`))

	// work.mal_id is unique. AniList created a work (no mal_id) and recorded
	// MAL's id for it, while an older MAL-scraped work still holds that
	// mal_id: the matched work is updated without mal_id, every run, and
	// the holder keeps it.
	holder := insert(&work.Work{TitleEn: ptr("Monster (MAL)"), MalID: ptr(1)})
	fresh := insert(&work.Work{TitleEn: ptr("Monster (AniList)")})
	_, err = ids.Insert(ctx(), &external_id.ExternalID{MediaKind: "work", Source: "myanimelist", SourceID: "1", MediaID: fresh, MatchedBy: "crossref"})
	require.NoError(t, err)
	for i := 0; i < 2; i++ {
		res = scrape(1, "https://myanimelist.net/manga/1/Monster", "Monster", nil)
		assert.Equal(t, fresh, res.Work.ID)
		assert.Equal(t, holder, res.MalIDHeldBy)
		assert.Nil(t, res.Work.MalID)
		assert.Equal(t, 3, *res.Work.Ranking)
	}
	h, err := repo.FindByMalID(ctx(), 1)
	require.NoError(t, err)
	assert.Equal(t, holder, h.ID)

	// A manga link whose record_id is not a uuid names no work.
	require.NoError(t, database.DB.Exec(`INSERT INTO myanimelist_link (type, name, link, record_id)
		VALUES ('manga', 'Junk', 'https://myanimelist.net/manga/9/Junk', 'abc')`).Error)
	res = scrape(9, "https://myanimelist.net/manga/9/Junk", "Junk", nil)
	assert.True(t, res.Created)
	_, err = svc.RecordLink(ctx(), "Junk", "https://myanimelist.net/manga/9/Junk", res.Work.ID)
	require.NoError(t, err)
	r, err := linkSvc.Resolve(ctx(), "https://myanimelist.net/manga/9/Junk")
	require.NoError(t, err)
	assert.Equal(t, res.Work.ID, r.RecordID)
}

// The manga handler end to end with the mal_id held by another work: the
// item succeeds (no unique-index failure) on every run.
func TestMALMangaScrapeWithMalIDHeldElsewhere(t *testing.T) {
	resetCatalog(t)
	url := "https://myanimelist.net/manga/267/Hellsing"
	h := newMALHarness(t, map[string]string{url: "manga-267-hellsing.html"})
	holder, err := h.works.Create(ctx(), &work.Work{TitleEn: ptr("Hellsing (old MAL row)"), MalID: ptr(267)})
	require.NoError(t, err)
	fresh, err := h.works.Create(ctx(), &work.Work{TitleEn: ptr("Hellsing (AniList)")})
	require.NoError(t, err)
	_, err = h.data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "work", Source: "myanimelist", SourceID: "267", MediaID: fresh.ID, MatchedBy: "crossref"})
	require.NoError(t, err)

	for i := 0; i < 2; i++ {
		c := progress.WithScope(context.Background(), h.scope)
		require.NoError(t, myanimelist.NewMangaPageScraper(h.deps).Handle(c, progress.Data{"url": url}))
	}
	assert.Empty(t, h.scope.Warnings())
	assert.Contains(t, h.logs.String(), "held by work "+holder.ID)
	got, err := h.works.FindByID(ctx(), fresh.ID)
	require.NoError(t, err)
	assert.NotNil(t, got.Chapters, "the matched work is updated")
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM work WHERE mal_id = 267`))
	r, err := h.links.Resolve(ctx(), url)
	require.NoError(t, err)
	assert.Equal(t, fresh.ID, r.RecordID)
}

// external_id naming a deleted title is moved to the live one, so MAL's
// source_record attaches to it.
func TestMALScrapeRepointsOrphanedExternalID(t *testing.T) {
	resetCatalog(t)
	h := newMALHarness(t, map[string]string{fmabMalURL: "anime-5114-fmab.html"})
	gone := uuid.NewString()
	_, err := h.data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "5114", MediaID: gone, MatchedBy: "crossref"})
	require.NoError(t, err)
	live, err := h.anime.Create(ctx(), &anime.Anime{TitleEn: ptr("Someone else's")})
	require.NoError(t, err)
	_, err = h.data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "1", MediaID: live.ID})
	require.NoError(t, err)

	h.scrapeAnime(t, fmabMalURL)
	var id string
	require.NoError(t, database.DB.Raw(`SELECT id::text FROM anime WHERE mal_id = 5114`).Row().Scan(&id))
	e, err := h.data.FindExternalID(ctx(), "anime", "myanimelist", "5114")
	require.NoError(t, err)
	assert.Equal(t, id, e.MediaID, "moved off the deleted title")
	assert.Equal(t, external_id.MatchedSource, e.MatchedBy)
	recs, err := h.data.SourceRecordsForMedia(ctx(), "anime", id)
	require.NoError(t, err)
	require.Len(t, recs, 1)
	assert.Equal(t, "myanimelist", recs[0].Source)

	// A row naming a live title is never moved.
	repo := external_id.NewExternalIDRepository(database)
	moved, err := repo.RepointOrphaned(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "1", MediaID: id})
	require.NoError(t, err)
	assert.False(t, moved)
}

// The manga page goes through the same merge: a work AniList owns the
// titles of keeps them, MAL's chapters and status (MAL first) are written.
func TestMALMangaScrapeMerges(t *testing.T) {
	resetCatalog(t)
	h := newMALHarness(t, map[string]string{"https://myanimelist.net/manga/267/Hellsing": "manga-267-hellsing.html"})
	w, err := h.works.Create(ctx(), &work.Work{TitleEn: ptr("Hellsing (AniList)"), TitleRomaji: ptr("HELLSING")})
	require.NoError(t, err)
	_, err = h.data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "work", Source: "myanimelist", SourceID: "267", MediaID: w.ID, MatchedBy: "crossref"})
	require.NoError(t, err)
	_, err = h.data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "work", Source: "anilist", SourceID: "30267", MediaID: w.ID, MatchedBy: "source"})
	require.NoError(t, err)
	rec := &catalog.Record{
		Ref:    catalog.Ref{Kind: taxonomy.MediaWork, Source: "anilist", SourceID: "30267"},
		Titles: []catalog.Title{{Lang: "en", Text: "Hellsing (AniList)"}, {Lang: "romaji", Text: "HELLSING"}},
	}
	require.NoError(t, (&catalog.Store{Data: h.data}).Save(ctx(), catalog.Fetched{Record: rec}))
	for _, col := range []string{"title_en", "title_romaji"} {
		require.NoError(t, h.data.SetProvenance(ctx(), "work", w.ID, col, "anilist"))
	}

	c := progress.WithScope(context.Background(), h.scope)
	require.NoError(t, myanimelist.NewMangaPageScraper(h.deps).Handle(c, progress.Data{"url": "https://myanimelist.net/manga/267/Hellsing"}))

	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM work`))
	got, err := h.works.FindByID(ctx(), w.ID)
	require.NoError(t, err)
	assert.Equal(t, "Hellsing (AniList)", *got.TitleEn)
	assert.Equal(t, "HELLSING", *got.TitleRomaji)
	assert.NotNil(t, got.Chapters)
	assert.NotNil(t, got.Status)
	assert.Equal(t, 267, *got.MalID)
	prov := provenance(t, h.data, "work", w.ID)
	assert.Equal(t, "anilist", prov["title_en"])
	assert.Equal(t, "myanimelist", prov["chapters"])
	assert.Equal(t, "myanimelist", prov["status"])
	assert.True(t, strings.Contains(*rawString(t, `SELECT record::text FROM source_record WHERE source = 'myanimelist' AND media_kind = 'work'`), `"267"`))
}

// Links are recorded by URL, then by MAL id under another slug form; never
// by name, which rewrote a remake's original's link.
func TestUpsertByLink(t *testing.T) {
	resetCatalog(t)
	repo := linkrepo.NewMyanimelistLinkRepository(database)
	original := uuid.NewString()
	_, err := repo.Upsert(ctx(), linkrepo.UpsertInput{Name: "Fruits Basket", Link: "https://myanimelist.net/anime/120/Fruits_Basket", Type: linkrepo.RecordAnime, AnimeID: original})
	require.NoError(t, err)

	// The 2019 remake collected with the same name: a new row.
	remake, prev, err := repo.UpsertByLink(ctx(), linkrepo.UpsertInput{Name: "Fruits Basket", Link: "https://myanimelist.net/anime/38680/Fruits_Basket_1st_Season", Type: linkrepo.RecordAnime})
	require.NoError(t, err)
	assert.Empty(t, prev, "inserted")
	old, err := repo.FindByLink(ctx(), "https://myanimelist.net/anime/120/Fruits_Basket")
	require.NoError(t, err)
	require.NotNil(t, old, "the original's link is not rewritten")
	assert.Equal(t, original, old.RowTarget())
	assert.NotEqual(t, old.ID, remake.ID)

	// The same MAL id under a new slug: that row moves to the new URL.
	moved, prev, err := repo.UpsertByLink(ctx(), linkrepo.UpsertInput{Name: "Fruits Basket (2001)", Link: "https://myanimelist.net/anime/120/Fruits_Basket_2001", Type: linkrepo.RecordAnime})
	require.NoError(t, err)
	assert.Equal(t, old.ID, moved.ID)
	assert.Equal(t, original, moved.RowTarget(), "keeps its target")
	assert.Equal(t, original, prev, "reports what it named before")
	assert.Equal(t, int64(2), rawInt(t, `SELECT count(*) FROM myanimelist_link`))

	// Staff links have no name fallback: two people sharing a name keep
	// two links.
	first, _, err := repo.UpsertByLink(ctx(), linkrepo.UpsertInput{Name: "Takahashi", Link: "https://myanimelist.net/people/1/Takahashi", Type: linkrepo.RecordStaff})
	require.NoError(t, err)
	_, _, err = repo.UpsertByLink(ctx(), linkrepo.UpsertInput{Name: "Takahashi", Link: "https://myanimelist.net/people/2/Takahashi", Type: linkrepo.RecordStaff})
	require.NoError(t, err)
	assert.Equal(t, int64(2), rawInt(t, `SELECT count(*) FROM myanimelist_link WHERE type = 'staff'`))
	// A person's name slug changing moves their link (same people id).
	renamed, _, err := repo.UpsertByLink(ctx(), linkrepo.UpsertInput{Name: "Rumiko Takahashi", Link: "https://myanimelist.net/people/1/Rumiko_Takahashi", Type: linkrepo.RecordStaff})
	require.NoError(t, err)
	assert.Equal(t, first.ID, renamed.ID)
	assert.Equal(t, "https://myanimelist.net/people/1/Rumiko_Takahashi", renamed.Link)
	assert.Equal(t, int64(2), rawInt(t, `SELECT count(*) FROM myanimelist_link WHERE type = 'staff'`))
	// Another record type under the same number is not that person.
	_, _, err = repo.UpsertByLink(ctx(), linkrepo.UpsertInput{Name: "Rumiko Takahashi", Link: "https://myanimelist.net/people/1/Rumiko_Takahashi_2", Type: linkrepo.RecordCharacter})
	require.NoError(t, err)
	assert.Equal(t, int64(2), rawInt(t, `SELECT count(*) FROM myanimelist_link WHERE type = 'staff'`))
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM myanimelist_link WHERE type = 'character'`))
}

// A slug-variant link naming a deleted row comes first, a later one names
// the live row: the live one is matched, the deleted id is not re-inserted.
func TestMalIDTargetsSkipDeletedRows(t *testing.T) {
	resetCatalog(t)
	svc := newAnimeService()
	works := newWorkService()
	linkRepo := linkrepo.NewMyanimelistLinkRepository(database)
	linkSvc := links.NewLinkService(linkRepo)
	live, err := anime.NewAnimeRepository(database).Insert(ctx(), &anime.Anime{TitleEn: ptr("Live")})
	require.NoError(t, err)
	gone := uuid.NewString()
	_, err = linkSvc.Record(ctx(), linkrepo.UpsertInput{Name: "Gone", Link: "https://myanimelist.net/anime/700", Type: linkrepo.RecordAnime, AnimeID: gone})
	require.NoError(t, err)
	_, err = linkSvc.Record(ctx(), linkrepo.UpsertInput{Name: "Live", Link: "https://myanimelist.net/anime/700/Live", Type: linkrepo.RecordAnime, AnimeID: live.ID})
	require.NoError(t, err)

	targets, err := linkSvc.MalIDTargets(ctx(), linkrepo.RecordAnime, 700)
	require.NoError(t, err)
	assert.Equal(t, []string{gone, live.ID}, []string{targets[0].RecordID, targets[1].RecordID}, "oldest link first")

	res, err := svc.UpsertFromMyAnimeList(ctx(), &anime.Anime{TitleEn: ptr("Live")}, "https://myanimelist.net/anime/700/Renamed", "Live", nil)
	require.NoError(t, err)
	assert.Equal(t, live.ID, res.Anime.ID)
	assert.False(t, res.Created)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime`), "the deleted id is not re-inserted")

	media := &catalog.ServiceMedia{Anime: svc, Works: works, Links: linkSvc}
	id, err := media.FindByMalID(ctx(), taxonomy.MediaAnime, 700)
	require.NoError(t, err)
	assert.Equal(t, live.ID, id, "the sync's lookup agrees")

	// Works the same.
	w, err := works.Create(ctx(), &work.Work{TitleEn: ptr("Live work")})
	require.NoError(t, err)
	_, err = linkSvc.Record(ctx(), linkrepo.UpsertInput{Name: "Gone work", Link: "https://myanimelist.net/manga/700", Type: linkrepo.RecordManga, RecordID: uuid.NewString()})
	require.NoError(t, err)
	_, err = linkSvc.Record(ctx(), linkrepo.UpsertInput{Name: "Live work", Link: "https://myanimelist.net/manga/700/Live", Type: linkrepo.RecordManga, RecordID: w.ID})
	require.NoError(t, err)
	wres, err := works.UpsertFromMyAnimeList(ctx(), &work.Work{MalID: ptr(700), TitleEn: ptr("Live work")}, "https://myanimelist.net/manga/700/Renamed", nil)
	require.NoError(t, err)
	assert.Equal(t, w.ID, wres.Work.ID)
	assert.False(t, wres.Created)
}

// The anime page names its source manga by one slug form, the manga page
// recorded its own URL under another: the work is still found by MAL id.
func TestMALScrapeSourceWorkUnderAnotherSlug(t *testing.T) {
	resetCatalog(t)
	h := newMALHarness(t, map[string]string{fmabMalURL: "anime-5114-fmab.html"})
	w, err := h.works.Create(ctx(), &work.Work{TitleEn: ptr("Fullmetal Alchemist"), MalID: ptr(25)})
	require.NoError(t, err)
	_, err = h.works.RecordLink(ctx(), "Fullmetal Alchemist", "https://myanimelist.net/manga/25/FMA_new_slug", w.ID)
	require.NoError(t, err)

	h.scrapeAnime(t, fmabMalURL)
	var src *string
	require.NoError(t, database.DB.Raw(`SELECT source_work_id::text FROM anime WHERE mal_id = 5114`).Row().Scan(&src))
	require.NotNil(t, src)
	assert.Equal(t, w.ID, *src)
	assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM myanimelist_link WHERE link = 'https://myanimelist.net/manga/25/Fullmetal_Alchemist' AND record_id IS NULL`),
		"not recorded as unresolved")
	assert.Contains(t, h.logs.String(), "Linked anime")
}

// Third review round.

// Two workers raced on one MAL id: external_id gives it to X, the merge is
// asked to file MAL's record under Y. Nothing is merged or stored under Y,
// and the record does not join to X through the wrong scrape either.
func TestScrapeMergeLeavesAnotherLiveTitlesRecord(t *testing.T) {
	resetCatalog(t)
	h := newMALHarness(t, nil)
	repo := anime.NewAnimeRepository(database)
	x, err := repo.Insert(ctx(), &anime.Anime{TitleEn: ptr("X")})
	require.NoError(t, err)
	y, err := repo.Insert(ctx(), &anime.Anime{TitleEn: ptr("Y")})
	require.NoError(t, err)
	_, err = h.data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "42", MediaID: x.ID})
	require.NoError(t, err)

	sm := catalog.NewScrapeMerge(h.data, &catalog.ServiceMedia{Anime: h.anime, Works: h.works, Links: h.links}, logger.New(logger.LevelError, io.Discard))
	rec := &catalog.Record{Ref: catalog.Ref{Kind: taxonomy.MediaAnime, Source: "myanimelist", SourceID: "42"}, URL: "https://myanimelist.net/anime/42/Y"}
	plan, err := sm.Merge(ctx(), y.ID, rec, catalog.Values{catalog.FieldTitleEn: "MAL title"}, false)
	require.NoError(t, err)
	assert.Empty(t, plan.Changes)
	assert.Zero(t, rawInt(t, `SELECT count(*) FROM source_record`))
	assert.Zero(t, rawInt(t, `SELECT count(*) FROM field_provenance`))
	got, err := h.anime.FindByID(ctx(), y.ID)
	require.NoError(t, err)
	assert.Equal(t, "Y", *got.TitleEn)
}

// A legacy link with a junk record_id and a valid anime_id claims its row:
// the title fallback must not match it.
func TestUnclaimedByTitleHonoursAnimeID(t *testing.T) {
	resetCatalog(t)
	svc := newAnimeService()
	row, err := anime.NewAnimeRepository(database).Insert(ctx(), &anime.Anime{TitleEn: ptr("Shared Name")})
	require.NoError(t, err)
	require.NoError(t, database.DB.Exec(`INSERT INTO myanimelist_link (type, name, link, anime_id, record_id)
		VALUES ('anime', 'Shared Name', 'https://myanimelist.net/anime/800/Shared_Name', ?, 'junk')`, row.ID).Error)

	found, err := anime.NewAnimeRepository(database).FindUnclaimedByTitle(ctx(), ptr("Shared Name"), nil)
	require.NoError(t, err)
	assert.Nil(t, found, "claimed through anime_id")

	res, err := svc.UpsertFromMyAnimeList(ctx(), &anime.Anime{TitleEn: ptr("Shared Name")}, "https://myanimelist.net/anime/801/Shared_Name", "Shared Name", nil)
	require.NoError(t, err)
	assert.True(t, res.Created)
	assert.NotEqual(t, row.ID, res.Anime.ID)
}

// An older slug-variant link naming another live row is moved to this URL:
// that is reported like an exact-URL repoint.
func TestRepointReportedForSlugVariantLink(t *testing.T) {
	resetCatalog(t)
	svc := newAnimeService()
	repo := anime.NewAnimeRepository(database)
	linkSvc := links.NewLinkService(linkrepo.NewMyanimelistLinkRepository(database))
	x, err := repo.Insert(ctx(), &anime.Anime{TitleEn: ptr("X")})
	require.NoError(t, err)
	y, err := repo.Insert(ctx(), &anime.Anime{TitleEn: ptr("Y")})
	require.NoError(t, err)
	_, err = external_id.NewExternalIDRepository(database).Insert(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "900", MediaID: x.ID})
	require.NoError(t, err)
	_, err = linkSvc.Record(ctx(), linkrepo.UpsertInput{Name: "Y", Link: "https://myanimelist.net/anime/900/Old_Slug", Type: linkrepo.RecordAnime, AnimeID: y.ID})
	require.NoError(t, err)

	res, err := svc.UpsertFromMyAnimeList(ctx(), &anime.Anime{TitleEn: ptr("X")}, "https://myanimelist.net/anime/900/New_Slug", "X", nil)
	require.NoError(t, err)
	assert.Equal(t, x.ID, res.Anime.ID)
	assert.Equal(t, y.ID, res.RepointedFrom)
	r, err := linkSvc.Resolve(ctx(), "https://myanimelist.net/anime/900/New_Slug")
	require.NoError(t, err)
	assert.Equal(t, x.ID, r.RecordID)

	// Works report it the same way.
	works := newWorkService()
	wa, err := works.Create(ctx(), &work.Work{TitleEn: ptr("WA")})
	require.NoError(t, err)
	wb, err := works.Create(ctx(), &work.Work{TitleEn: ptr("WB")})
	require.NoError(t, err)
	_, err = linkSvc.Record(ctx(), linkrepo.UpsertInput{Name: "WB", Link: "https://myanimelist.net/manga/900/Old", Type: linkrepo.RecordManga, RecordID: wb.ID})
	require.NoError(t, err)
	from, err := works.RecordLink(ctx(), "WA", "https://myanimelist.net/manga/900/New", wa.ID)
	require.NoError(t, err)
	assert.Equal(t, wb.ID, from)
	from, err = works.RecordLink(ctx(), "WA", "https://myanimelist.net/manga/900/New", wa.ID)
	require.NoError(t, err)
	assert.Empty(t, from, "already here")

	// Without Links, RecordLink does nothing (no panic).
	bare := workservice.NewWorkService(work.NewWorkRepository(database), work_character_link.NewWorkCharacterLinkRepository(database), nil, nil)
	from, err = bare.RecordLink(ctx(), "WA", "https://myanimelist.net/manga/901/X", wa.ID)
	require.NoError(t, err)
	assert.Empty(t, from)
}

// racingCatalog lets "another worker" finish the same new MAL id between this
// scrape's insert and its merge: the window two workers race in.
type racingCatalog struct {
	myanimelist.CatalogMerge
	before func()
}

func (r *racingCatalog) Merge(ctx context.Context, mediaID string, rec *catalog.Record, vals catalog.Values, isNew bool) (*catalog.Plan, error) {
	if r.before != nil {
		f := r.before
		r.before = nil
		f()
	}
	return r.CatalogMerge.Merge(ctx, mediaID, rec, vals, isNew)
}

// Two workers scrape one new MAL id; the loser finds the external_id on
// the winner's row at its merge: its own new row is dropped (the link
// moves to the winner), the item fails, and the retry lands on the winner.
func TestMALScrapeLosingCreateRaceLeavesOneRow(t *testing.T) {
	resetCatalog(t)
	h := newMALHarness(t, map[string]string{fmabMalURL: "anime-5114-fmab.html"})
	other := newMALHarness(t, map[string]string{fmabMalURL: "anime-5114-fmab.html"})
	var winner string
	h.deps.Catalog = &racingCatalog{CatalogMerge: h.deps.Catalog, before: func() {
		// The other worker matched nothing too (its row is created now)
		// and records the external_id first.
		a, err := anime.NewAnimeRepository(database).Insert(ctx(), &anime.Anime{TitleEn: ptr("Fullmetal Alchemist: Brotherhood")})
		require.NoError(t, err)
		winner = a.ID
		_, err = other.data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "5114", MediaID: winner, MatchedBy: external_id.MatchedSource})
		require.NoError(t, err)
	}}
	err := h.scrapeAnimeErr(fmabMalURL)
	require.ErrorContains(t, err, "MAL anime 5114 belongs to anime "+winner)
	assert.ErrorContains(t, err, "retry will scrape onto it")

	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime`), "the duplicate is gone")
	assert.Nil(t, rawString(t, `SELECT mal_id::text FROM anime WHERE id = ?`, winner), "nothing written to the winner yet")
	r, err := h.links.Resolve(ctx(), fmabMalURL)
	require.NoError(t, err)
	assert.Equal(t, winner, r.RecordID, "the link moved to the winner")

	h.scrapeAnime(t, fmabMalURL)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime`))
	assert.Equal(t, int64(5114), rawInt(t, `SELECT mal_id FROM anime WHERE id = ?`, winner), "the retry writes to the winner")
	assert.Equal(t, "myanimelist", provenance(t, h.data, "anime", winner)["synopsis"])
}

// The scrape matched B (by its link) while external_id names A (recorded
// by a sync between the scrape's match and its merge): no mal_id, merged
// column or provenance is written to B, the item fails, and the retry
// lands on A with the MAL id and the link.
func TestMALScrapeForeignOnAMatchedRow(t *testing.T) {
	for _, before := range []*int{nil, ptr(9999)} {
		resetCatalog(t)
		h := newMALHarness(t, map[string]string{fmabMalURL: "anime-5114-fmab.html"})
		repo := anime.NewAnimeRepository(database)
		b, err := repo.Insert(ctx(), &anime.Anime{TitleEn: ptr("FMA:B (link)"), MalID: before})
		require.NoError(t, err)
		a, err := repo.Insert(ctx(), &anime.Anime{TitleEn: ptr("FMA:B (sync)")})
		require.NoError(t, err)
		_, err = h.links.Record(ctx(), linkrepo.UpsertInput{Name: "FMA:B", Link: fmabMalURL, Type: linkrepo.RecordAnime, AnimeID: b.ID})
		require.NoError(t, err)
		h.deps.Catalog = &racingCatalog{CatalogMerge: h.deps.Catalog, before: func() {
			_, err := h.data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "5114", MediaID: a.ID, MatchedBy: external_id.MatchedSource})
			require.NoError(t, err)
		}}
		require.ErrorContains(t, h.scrapeAnimeErr(fmabMalURL), "MAL anime 5114 belongs to anime "+a.ID)

		assert.Equal(t, int64(2), rawInt(t, `SELECT count(*) FROM anime`), "a matched row is never deleted")
		assert.Equal(t, malIDText(before), rawString(t, `SELECT mal_id::text FROM anime WHERE id = ?`, b.ID), "B gets no MAL id")
		assert.Nil(t, rawString(t, `SELECT synopsis FROM anime WHERE id = ?`, b.ID), "nor merged columns")
		assert.Empty(t, provenance(t, h.data, "anime", b.ID))

		h.scrapeAnime(t, fmabMalURL)
		assert.Equal(t, int64(5114), rawInt(t, `SELECT mal_id FROM anime WHERE id = ?`, a.ID))
		assert.Equal(t, malIDText(before), rawString(t, `SELECT mal_id::text FROM anime WHERE id = ?`, b.ID))
		assert.Equal(t, "myanimelist", provenance(t, h.data, "anime", a.ID)["synopsis"])
		r, err := h.links.Resolve(ctx(), fmabMalURL)
		require.NoError(t, err)
		assert.Equal(t, a.ID, r.RecordID)
		found, err := h.anime.FindByMalID(ctx(), 5114)
		require.NoError(t, err)
		assert.Equal(t, a.ID, found.ID)
	}
}

// The same on the manga page, where mal_id is unique: B never takes it, so
// A can on the retry. A work the scrape created is dropped.
func TestMALMangaScrapeForeignMalID(t *testing.T) {
	const hellsing = "https://myanimelist.net/manga/267/Hellsing"
	resetCatalog(t)
	h := newMALHarness(t, map[string]string{hellsing: "manga-267-hellsing.html"})
	repo := work.NewWorkRepository(database)
	b, err := repo.Insert(ctx(), &work.Work{TitleEn: ptr("Hellsing (link)")})
	require.NoError(t, err)
	a, err := repo.Insert(ctx(), &work.Work{TitleEn: ptr("Hellsing (sync)")})
	require.NoError(t, err)
	_, err = h.links.Record(ctx(), linkrepo.UpsertInput{Name: "Hellsing", Link: hellsing, Type: linkrepo.RecordManga, RecordID: b.ID})
	require.NoError(t, err)
	linkA := func() {
		_, err := h.data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "work", Source: "myanimelist", SourceID: "267", MediaID: a.ID, MatchedBy: external_id.MatchedSource})
		require.NoError(t, err)
	}
	catalogMerge := h.deps.Catalog
	h.deps.Catalog = &racingCatalog{CatalogMerge: catalogMerge, before: linkA}
	require.ErrorContains(t, h.scrapeMangaErr(hellsing), "MAL work 267 belongs to work "+a.ID)
	assert.Equal(t, int64(2), rawInt(t, `SELECT count(*) FROM work`))
	assert.Nil(t, rawString(t, `SELECT mal_id::text FROM work WHERE id = ?`, b.ID), "B gets no MAL id")
	assert.Empty(t, provenance(t, h.data, "work", b.ID))

	h.deps.Catalog = catalogMerge
	h.scrapeManga(t, hellsing)
	assert.Equal(t, int64(267), rawInt(t, `SELECT mal_id FROM work WHERE id = ?`, a.ID))
	assert.Nil(t, rawString(t, `SELECT mal_id::text FROM work WHERE id = ?`, b.ID))
	r, err := h.links.Resolve(ctx(), hellsing)
	require.NoError(t, err)
	assert.Equal(t, a.ID, r.RecordID)

	// Nothing matched: the new work is dropped, nothing else written.
	resetCatalog(t)
	h = newMALHarness(t, map[string]string{hellsing: "manga-267-hellsing.html"})
	a, err = repo.Insert(ctx(), &work.Work{TitleEn: ptr("Hellsing (sync)")})
	require.NoError(t, err)
	h.deps.Catalog = &racingCatalog{CatalogMerge: h.deps.Catalog, before: linkA}
	require.ErrorContains(t, h.scrapeMangaErr(hellsing), "dropped the work")
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM work`))
	assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM myanimelist_link`))
}

func malIDText(p *int) *string {
	if p == nil {
		return nil
	}
	return ptr(strconv.Itoa(*p))
}

func (h *malHarness) scrapeAnimeErr(url string) error {
	return myanimelist.NewAnimePageScraper(h.deps).Handle(progress.WithScope(context.Background(), h.scope), progress.Data{"url": url})
}

func (h *malHarness) scrapeMangaErr(url string) error {
	return myanimelist.NewMangaPageScraper(h.deps).Handle(progress.WithScope(context.Background(), h.scope), progress.Data{"url": url})
}

func (h *malHarness) scrapeManga(t *testing.T, url string) {
	t.Helper()
	require.NoError(t, h.scrapeMangaErr(url))
	assert.Empty(t, h.scope.Warnings(), "item would be partial:\n%s", h.logs.String())
}

// The scrape (no exact link for this URL) and the catalog matcher pick the
// same row for a MAL id two live rows were linked under: the oldest link.
func TestMALIDResolvesAlikeForScrapeAndSync(t *testing.T) {
	resetCatalog(t)
	repo := anime.NewAnimeRepository(database)
	svc := newAnimeService()
	linkSvc := links.NewLinkService(linkrepo.NewMyanimelistLinkRepository(database))
	older, err := repo.Insert(ctx(), &anime.Anime{TitleEn: ptr("Older")})
	require.NoError(t, err)
	newer, err := repo.Insert(ctx(), &anime.Anime{TitleEn: ptr("Newer")})
	require.NoError(t, err)
	// Links are oldest first by id; the slugless one is the newer.
	require.NoError(t, database.DB.Exec(`INSERT INTO myanimelist_link (type, name, link, record_id)
		VALUES ('anime', 'Older', 'https://myanimelist.net/anime/910/Slug', ?)`, older.ID).Error)
	require.NoError(t, database.DB.Exec(`INSERT INTO myanimelist_link (type, name, link, record_id)
		VALUES ('anime', 'Newer', 'https://myanimelist.net/anime/910', ?)`, newer.ID).Error)

	media := &catalog.ServiceMedia{Anime: svc, Works: newWorkService(), Links: linkSvc}
	synced, err := media.FindByMalID(ctx(), "anime", 910)
	require.NoError(t, err)
	res, err := svc.UpsertFromMyAnimeList(ctx(), &anime.Anime{TitleEn: ptr("Older")}, "https://myanimelist.net/anime/910/Other_Slug", "Older", nil)
	require.NoError(t, err)
	assert.Equal(t, older.ID, synced)
	assert.Equal(t, older.ID, res.Anime.ID)
}

// slugClash makes the next failures inserts into table take url_slug
// "taken-slug" (another row's), as two concurrent inserts picking the same
// free slug would. A sequence counts them: it is not rolled back with the
// failed statement.
func slugClash(t *testing.T, table string, failures int) {
	t.Helper()
	exec := func(sql string) { require.NoError(t, database.DB.Exec(sql).Error) }
	exec(`DROP SEQUENCE IF EXISTS test_slug_seq`)
	exec(`CREATE SEQUENCE test_slug_seq`)
	exec(fmt.Sprintf(`CREATE OR REPLACE FUNCTION test_slug_clash() RETURNS trigger AS $$
		BEGIN
			IF nextval('test_slug_seq') <= %d THEN
				NEW.url_slug := 'taken-slug';
			END IF;
			RETURN NEW;
		END $$ LANGUAGE plpgsql`, failures))
	// Named to fire after the table's own url_slug trigger.
	exec(`CREATE TRIGGER zz_test_slug_clash BEFORE INSERT ON "` + table + `" FOR EACH ROW EXECUTE FUNCTION test_slug_clash()`)
	t.Cleanup(func() {
		database.DB.Exec(`DROP FUNCTION IF EXISTS test_slug_clash() CASCADE`)
		database.DB.Exec(`DROP SEQUENCE IF EXISTS test_slug_seq`)
	})
}

// A url_slug collision is not the row existing: the insert is retried once
// (the slug trigger then picks another), and a second collision fails the
// scrape. Never reported as a match the scrape did not make.
func TestMALScrapeURLSlugCollision(t *testing.T) {
	for _, failures := range []int{1, 2} {
		// Anime: reviving a deleted id the link names.
		reset(t)
		svc := newAnimeService()
		dead := uuid.NewString()
		require.NoError(t, database.DB.Exec(`INSERT INTO anime (id, title_en, url_slug) VALUES (?, 'Holder', 'taken-slug')`, uuid.NewString()).Error)
		require.NoError(t, database.DB.Exec(`INSERT INTO myanimelist_link (type, name, link, anime_id, record_id) VALUES ('anime', 'Slug', 'https://myanimelist.net/anime/801/Slug', ?, ?)`, dead, dead).Error)
		slugClash(t, "anime", failures)
		res, err := svc.UpsertFromMyAnimeList(ctx(), &anime.Anime{TitleEn: ptr("Slug")}, "https://myanimelist.net/anime/801/Slug", "Slug", []string{"title_en"})
		require.NoError(t, database.DB.Exec(`DROP FUNCTION test_slug_clash() CASCADE`).Error)
		if failures == 1 {
			require.NoError(t, err)
			assert.True(t, res.Created, "this scrape inserted it")
			assert.Equal(t, dead, res.Anime.ID)
		} else {
			require.Error(t, err)
			assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM anime WHERE id = ?`, dead))
		}

		// Work: nothing matched, a new work.
		reset(t)
		works := newWorkService()
		require.NoError(t, database.DB.Exec(`INSERT INTO work (id, title_en, url_slug) VALUES (?, 'Holder', 'taken-slug')`, uuid.NewString()).Error)
		slugClash(t, "work", failures)
		wres, err := works.UpsertFromMyAnimeList(ctx(), &work.Work{MalID: ptr(802), TitleEn: ptr("Slug")}, "https://myanimelist.net/manga/802/Slug", []string{"title_en"})
		require.NoError(t, database.DB.Exec(`DROP FUNCTION test_slug_clash() CASCADE`).Error)
		if failures == 1 {
			require.NoError(t, err)
			assert.True(t, wres.Created, "this scrape inserted it")
			assert.Equal(t, int64(802), rawInt(t, `SELECT mal_id FROM work WHERE id = ?`, wres.Work.ID))
		} else {
			require.Error(t, err)
			assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM work WHERE mal_id = 802`))
		}
	}
}

// insertsFirst is a work repository where "another worker" inserts a work
// with the same mal_id just before this scrape's insert.
type insertsFirst struct {
	work.Repository
	rival *work.Work
}

func (r *insertsFirst) Insert(ctx context.Context, in *work.Work) (*work.Work, error) {
	if r.rival == nil && in.MalID != nil {
		var err error
		if r.rival, err = r.Repository.Insert(ctx, &work.Work{TitleEn: ptr("Rival"), MalID: in.MalID}); err != nil {
			return nil, err
		}
	}
	return r.Repository.Insert(ctx, in)
}

func (r *insertsFirst) Upsert(ctx context.Context, in *work.Work, skip ...string) (*work.Work, error) {
	if r.rival == nil && in.ID == "" && in.MalID != nil {
		var err error
		if r.rival, err = r.Repository.Insert(ctx, &work.Work{TitleEn: ptr("Rival"), MalID: in.MalID}); err != nil {
			return nil, err
		}
	}
	return r.Repository.Upsert(ctx, in, skip...)
}

// Another worker inserts a work with the MAL id between this scrape's match
// and its write. Without a merge (mal_id written with the row) the insert
// hits the unique index and that work is the match, never "created". With
// the merge, mal_id waits for it, so the rival is never touched: the
// scrape's own work claims nothing the rival holds.
func TestMALMangaScrapeWorkInsertedMeanwhile(t *testing.T) {
	const hellsing = "https://myanimelist.net/manga/267/Hellsing"
	reset(t)
	repo := &insertsFirst{Repository: work.NewWorkRepository(database)}
	svc := newWorkService().(*workservice.WorkService)
	svc.Works = repo
	res, err := svc.UpsertFromMyAnimeList(ctx(), &work.Work{MalID: ptr(267), TitleEn: ptr("Hellsing")}, hellsing, nil)
	require.NoError(t, err)
	assert.False(t, res.Created)
	assert.Equal(t, repo.rival.ID, res.Work.ID)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM work`))

	resetCatalog(t)
	h := newMALHarness(t, map[string]string{hellsing: "manga-267-hellsing.html"})
	repo = &insertsFirst{Repository: work.NewWorkRepository(database)}
	svc = newWorkService().(*workservice.WorkService)
	svc.Works = repo
	h.works, h.deps.Works = svc, svc
	h.scrapeManga(t, hellsing)
	require.Nil(t, repo.rival, "no mal_id in the insert, so nothing to race")
}

// revivesFirst is an anime repository where "another worker" revives the
// deleted id a link names just before this scrape writes it.
type revivesFirst struct {
	anime.Repository
	id      string
	revived bool
}

func (r *revivesFirst) revive(ctx context.Context, in *anime.Anime) error {
	if r.revived || in.ID != r.id {
		return nil
	}
	r.revived = true
	_, err := r.Repository.InsertAt(ctx, &anime.Anime{ID: r.id, TitleEn: ptr("Revived elsewhere")})
	return err
}

func (r *revivesFirst) InsertAt(ctx context.Context, in *anime.Anime) (*anime.Anime, error) {
	if err := r.revive(ctx, in); err != nil {
		return nil, err
	}
	return r.Repository.InsertAt(ctx, in)
}

func (r *revivesFirst) Upsert(ctx context.Context, in *anime.Anime, skip ...string) (*anime.Anime, error) {
	if err := r.revive(ctx, in); err != nil {
		return nil, err
	}
	return r.Repository.Upsert(ctx, in, skip...)
}

// A deleted id the link names, revived by another worker between this
// scrape's match and its write, is a match: never deleted on a foreign
// MAL id, and given no MAL id.
func TestMALScrapeNeverDeletesARowRevivedMeanwhile(t *testing.T) {
	resetCatalog(t)
	h := newMALHarness(t, map[string]string{fmabMalURL: "anime-5114-fmab.html"})
	dead := uuid.NewString()
	repo := &revivesFirst{Repository: anime.NewAnimeRepository(database), id: dead}
	svc := newAnimeService().(*animeservice.AnimeService)
	svc.Anime = repo
	h.anime, h.deps.Anime = svc, svc
	_, err := h.links.Record(ctx(), linkrepo.UpsertInput{Name: "FMA:B", Link: fmabMalURL, Type: linkrepo.RecordAnime, AnimeID: dead})
	require.NoError(t, err)
	a, err := repo.Repository.Insert(ctx(), &anime.Anime{TitleEn: ptr("FMA:B (sync)")})
	require.NoError(t, err)
	h.deps.Catalog = &racingCatalog{CatalogMerge: h.deps.Catalog, before: func() {
		_, err := h.data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "5114", MediaID: a.ID, MatchedBy: external_id.MatchedSource})
		require.NoError(t, err)
	}}
	require.ErrorContains(t, h.scrapeAnimeErr(fmabMalURL), "matched")

	assert.True(t, repo.revived)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime WHERE id = ?`, dead), "the revived row is never deleted")
	assert.Nil(t, rawString(t, `SELECT mal_id::text FROM anime WHERE id = ?`, dead), "and gets no MAL id")
}

// Repoint moves each column only where it names the row: a link whose
// record_id names a live row keeps it when its stale anime_id moves.
func TestLinkRepointMovesOnlyTheMatchingColumn(t *testing.T) {
	reset(t)
	repo := linkrepo.NewMyanimelistLinkRepository(database)
	live, dropped, owner := uuid.NewString(), uuid.NewString(), uuid.NewString()
	require.NoError(t, database.DB.Exec(`INSERT INTO myanimelist_link (type, name, link, anime_id, record_id) VALUES
		('anime', 'Mixed', 'https://myanimelist.net/anime/701/Mixed', ?, ?),
		('anime', 'Dropped', 'https://myanimelist.net/anime/702/Dropped', ?, ?)`, dropped, live, dropped, dropped).Error)
	n, err := repo.Repoint(ctx(), dropped, owner)
	require.NoError(t, err)
	assert.Equal(t, int64(3), n)
	assert.Equal(t, live, *rawString(t, `SELECT record_id FROM myanimelist_link WHERE name = 'Mixed'`))
	assert.Equal(t, owner, *rawString(t, `SELECT anime_id FROM myanimelist_link WHERE name = 'Mixed'`))
	assert.Equal(t, owner, *rawString(t, `SELECT record_id FROM myanimelist_link WHERE name = 'Dropped'`))
	assert.Equal(t, owner, *rawString(t, `SELECT anime_id FROM myanimelist_link WHERE name = 'Dropped'`))
}

// DeleteCreated is one transaction: when the delete fails, the links it
// moved are put back.
func TestDeleteCreatedIsOneTransaction(t *testing.T) {
	reset(t)
	svc := newAnimeService()
	a, err := anime.NewAnimeRepository(database).Insert(ctx(), &anime.Anime{TitleEn: ptr("Undeletable")})
	require.NoError(t, err)
	require.NoError(t, database.DB.Exec(`INSERT INTO myanimelist_link (type, name, link, anime_id, record_id) VALUES ('anime', 'U', 'https://myanimelist.net/anime/803/U', ?, ?)`, a.ID, a.ID).Error)
	require.NoError(t, database.DB.Exec(`CREATE OR REPLACE FUNCTION test_no_delete() RETURNS trigger AS $$
		BEGIN RAISE EXCEPTION 'no delete'; END $$ LANGUAGE plpgsql`).Error)
	t.Cleanup(func() { database.DB.Exec(`DROP FUNCTION IF EXISTS test_no_delete() CASCADE`) })
	require.NoError(t, database.DB.Exec(`CREATE TRIGGER test_no_delete BEFORE DELETE ON anime FOR EACH ROW EXECUTE FUNCTION test_no_delete()`).Error)

	require.Error(t, svc.DeleteCreated(ctx(), a.ID, uuid.NewString()))
	// Without Tx it refuses rather than delete non-atomically.
	noTx := newAnimeService().(*animeservice.AnimeService)
	noTx.Tx = nil
	require.ErrorContains(t, noTx.DeleteCreated(ctx(), a.ID, ""), "needs Tx")
	assert.Equal(t, a.ID, *rawString(t, `SELECT record_id FROM myanimelist_link WHERE link = 'https://myanimelist.net/anime/803/U'`))
	assert.Equal(t, a.ID, *rawString(t, `SELECT anime_id FROM myanimelist_link WHERE link = 'https://myanimelist.net/anime/803/U'`))
}

// failingCatalog fails the next Merge: a database error or a timeout after
// the scrape's write.
type failingCatalog struct {
	myanimelist.CatalogMerge
	failed bool
}

func (f *failingCatalog) Merge(ctx context.Context, mediaID string, rec *catalog.Record, vals catalog.Values, isNew bool) (*catalog.Plan, error) {
	if !f.failed {
		f.failed = true
		return nil, errors.New("merge failed")
	}
	return f.CatalogMerge.Merge(ctx, mediaID, rec, vals, isNew)
}

// A row the scrape created is dropped when the merge fails: it has no
// mal_id (a work no link either), so nothing would find it. The retry
// creates exactly one.
func TestMALScrapeMergeErrorLeavesNoCreatedRow(t *testing.T) {
	const hellsing = "https://myanimelist.net/manga/267/Hellsing"
	resetCatalog(t)
	h := newMALHarness(t, map[string]string{fmabMalURL: "anime-5114-fmab.html", hellsing: "manga-267-hellsing.html"})
	h.deps.Catalog = &failingCatalog{CatalogMerge: h.deps.Catalog}
	require.ErrorContains(t, h.scrapeAnimeErr(fmabMalURL), "merge failed")
	assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM anime`))
	h.scrapeAnime(t, fmabMalURL)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime`))
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime WHERE mal_id = 5114`))

	h.deps.Catalog = &failingCatalog{CatalogMerge: h.deps.Catalog.(*failingCatalog).CatalogMerge}
	require.ErrorContains(t, h.scrapeMangaErr(hellsing), "merge failed")
	assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM work`))
	h.scrapeManga(t, hellsing)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM work`))
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM work WHERE mal_id = 267`))
}

// Another work takes the MAL id between this scrape's insert and its claim:
// the scrape's new work is dropped and the item fails, before the merge
// commits anything for it; the retry matches the holder by mal_id.
func TestMALMangaScrapeCreatedWorkLosesTheClaim(t *testing.T) {
	const hellsing = "https://myanimelist.net/manga/267/Hellsing"
	resetCatalog(t)
	h := newMALHarness(t, map[string]string{hellsing: "manga-267-hellsing.html"})
	var rival string
	h.deps.Works = &workClaimRace{WorkServiceImpl: h.works, before: func() {
		w, err := work.NewWorkRepository(database).Insert(ctx(), &work.Work{MalID: ptr(267), TitleEn: ptr("Hellsing (other)")})
		require.NoError(t, err)
		rival = w.ID
	}}
	err := h.scrapeMangaErr(hellsing)
	require.ErrorContains(t, err, "MAL work 267 is held by work "+rival)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM work`), "only the holder is left")
	assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM external_id WHERE media_id <> ?`, rival), "nothing names the dropped work")
	assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM field_provenance WHERE media_id <> ?`, rival))

	h.deps.Works = h.works
	h.scrapeManga(t, hellsing)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM work`))
	r, err := h.links.Resolve(ctx(), hellsing)
	require.NoError(t, err)
	assert.Equal(t, rival, r.RecordID)
}

// deletesFirst deletes the matched row just before the scrape writes it:
// another process removing it between the match and the write.
type deletesFirstAnime struct{ anime.Repository }

func (r *deletesFirstAnime) Update(ctx context.Context, in *anime.Anime, skip ...string) (*anime.Anime, error) {
	_ = r.Repository.Delete(ctx, in.ID)
	return r.Repository.Update(ctx, in, skip...)
}

func (r *deletesFirstAnime) Upsert(ctx context.Context, in *anime.Anime, skip ...string) (*anime.Anime, error) {
	_ = r.Repository.Delete(ctx, in.ID)
	return r.Repository.Upsert(ctx, in, skip...)
}

type deletesFirstWork struct{ work.Repository }

func (r *deletesFirstWork) Update(ctx context.Context, in *work.Work, skip ...string) (*work.Work, error) {
	_ = r.Repository.Delete(ctx, in.ID)
	return r.Repository.Update(ctx, in, skip...)
}

func (r *deletesFirstWork) Upsert(ctx context.Context, in *work.Work, skip ...string) (*work.Work, error) {
	_ = r.Repository.Delete(ctx, in.ID)
	return r.Repository.Upsert(ctx, in, skip...)
}

// A matched row deleted between the match and the write is never
// re-inserted (with the MAL id, reported as not created): the item fails
// and its retry matches again.
func TestMALScrapeMatchedRowDeletedMeanwhile(t *testing.T) {
	reset(t)
	a, err := anime.NewAnimeRepository(database).Insert(ctx(), &anime.Anime{MalID: ptr(901), TitleEn: ptr("Gone")})
	require.NoError(t, err)
	svc := newAnimeService().(*animeservice.AnimeService)
	svc.Anime = &deletesFirstAnime{Repository: svc.Anime}
	_, err = svc.UpsertFromMyAnimeList(ctx(), &anime.Anime{TitleEn: ptr("Gone")}, "https://myanimelist.net/anime/901/Gone", "Gone", nil)
	require.ErrorIs(t, err, rowsql.ErrRowGone)
	assert.ErrorContains(t, err, a.ID)
	assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM anime`))

	w, err := work.NewWorkRepository(database).Insert(ctx(), &work.Work{MalID: ptr(902), TitleEn: ptr("Gone")})
	require.NoError(t, err)
	works := newWorkService().(*workservice.WorkService)
	works.Works = &deletesFirstWork{Repository: works.Works}
	_, err = works.UpsertFromMyAnimeList(ctx(), &work.Work{MalID: ptr(902), TitleEn: ptr("Gone")}, "https://myanimelist.net/manga/902/Gone", nil)
	require.ErrorIs(t, err, rowsql.ErrRowGone)
	assert.ErrorContains(t, err, w.ID)
	assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM work`))
}
