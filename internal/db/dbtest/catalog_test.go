//go:build integration

package dbtest

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/anilist"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/field_provenance"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/source_record"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work_character_link"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/services/catalogdata"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
	workservice "github.com/weeb-vip/anime-scraper-go/internal/services/work"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

func resetCatalog(t *testing.T) {
	t.Helper()
	reset(t)
	require.NoError(t, database.DB.Exec(`TRUNCATE external_id, source_record, field_provenance`).Error)
}

func newCatalogData() catalogdata.CatalogDataServiceImpl {
	return catalogdata.NewCatalogDataService(
		external_id.NewExternalIDRepository(database),
		source_record.NewSourceRecordRepository(database),
		field_provenance.NewFieldProvenanceRepository(database),
	)
}

func newWorkService() workservice.WorkServiceImpl {
	return workservice.NewWorkService(work.NewWorkRepository(database), work_character_link.NewWorkCharacterLinkRepository(database),
		linkrepo.NewMyanimelistLinkRepository(database), external_id.NewExternalIDRepository(database))
}

func TestExternalIDRepository(t *testing.T) {
	resetCatalog(t)
	repo := external_id.NewExternalIDRepository(database)
	id := "11111111-1111-1111-1111-111111111111"

	ok, err := repo.Insert(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "anilist", SourceID: "1", MediaID: id, URL: ptr("https://anilist.co/anime/1")})
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = repo.Insert(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "anilist", SourceID: "1", MediaID: "22222222-2222-2222-2222-222222222222"})
	require.NoError(t, err)
	assert.False(t, ok, "never repointed")

	got, err := repo.Find(ctx(), "anime", "anilist", "1")
	require.NoError(t, err)
	assert.Equal(t, id, got.MediaID)
	assert.Equal(t, "source", got.MatchedBy, "default")
	assert.False(t, got.CreatedAt.IsZero())

	missing, err := repo.Find(ctx(), "work", "anilist", "1")
	require.NoError(t, err)
	assert.Nil(t, missing, "kind is part of the key")

	_, err = repo.Insert(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "1", MediaID: id, MatchedBy: "crossref"})
	require.NoError(t, err)
	all, err := repo.ForMedia(ctx(), "anime", id)
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, "anilist", all[0].Source)
	assert.Equal(t, "crossref", all[1].MatchedBy)
}

func TestExternalIDMalIDs(t *testing.T) {
	resetCatalog(t)
	svc := newAnimeService()
	works := newWorkService()
	data := newCatalogData()

	matched, err := svc.Create(ctx(), &anime.Anime{TitleEn: ptr("Matched"), MalID: ptr(5114)})
	require.NoError(t, err)
	_, err = svc.Create(ctx(), &anime.Anime{TitleEn: ptr("Unmatched"), MalID: ptr(21)})
	require.NoError(t, err)
	// anime.mal_id is unique: no second row can share 21.
	_, err = svc.Create(ctx(), &anime.Anime{TitleEn: ptr("Duplicate"), MalID: ptr(21)})
	require.ErrorIs(t, err, anime.ErrMalIDTaken)
	_, err = svc.Create(ctx(), &anime.Anime{TitleEn: ptr("No MAL id")})
	require.NoError(t, err)
	_, err = works.Create(ctx(), &work.Work{TitleEn: ptr("Berserk"), MalID: ptr(2)})
	require.NoError(t, err)
	_, err = data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "anilist", SourceID: "5114", MediaID: matched.ID})
	require.NoError(t, err)
	// Another source's match does not count as AniList's.
	_, err = data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "mangadex", SourceID: "x", MediaID: matched.ID})
	require.NoError(t, err)

	all, err := data.MalIDs(ctx(), "anime", "")
	require.NoError(t, err)
	assert.Equal(t, []int{21, 5114}, all, "ascending")
	unmatched, err := data.MalIDs(ctx(), "anime", "anilist")
	require.NoError(t, err)
	assert.Equal(t, []int{21}, unmatched)
	manga, err := data.MalIDs(ctx(), "work", "anilist")
	require.NoError(t, err)
	assert.Equal(t, []int{2}, manga)
	_, err = data.MalIDs(ctx(), "novel", "")
	assert.Error(t, err)
}

func TestSourceRecordRepository(t *testing.T) {
	resetCatalog(t)
	repo := source_record.NewSourceRecordRepository(database)
	ids := external_id.NewExternalIDRepository(database)
	mediaID := "11111111-1111-1111-1111-111111111111"

	require.NoError(t, repo.Upsert(ctx(), &source_record.SourceRecord{
		MediaKind: "anime", Source: "anilist", SourceID: "1",
		Payload: `{"id": 1, "title": {"romaji": "X"}}`, Record: `{"Ref": {"Kind": "anime"}}`, Hash: "h1",
	}))
	first, err := repo.Find(ctx(), "anime", "anilist", "1")
	require.NoError(t, err)
	assert.JSONEq(t, `{"id": 1, "title": {"romaji": "X"}}`, first.Payload)
	assert.Equal(t, "h1", first.Hash)
	tick()

	require.NoError(t, repo.Upsert(ctx(), &source_record.SourceRecord{
		MediaKind: "anime", Source: "anilist", SourceID: "1", Payload: `{"id": 1}`, Record: `{}`, Hash: "h2",
	}))
	second, err := repo.Find(ctx(), "anime", "anilist", "1")
	require.NoError(t, err)
	assert.Equal(t, "h2", second.Hash)
	assert.True(t, second.FetchedAt.After(first.FetchedAt))

	none, err := repo.Find(ctx(), "anime", "anilist", "2")
	require.NoError(t, err)
	assert.Nil(t, none)

	forMedia, err := repo.ForMedia(ctx(), "anime", mediaID)
	require.NoError(t, err)
	assert.Empty(t, forMedia, "not matched yet")
	_, err = ids.Insert(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "anilist", SourceID: "1", MediaID: mediaID})
	require.NoError(t, err)
	forMedia, err = repo.ForMedia(ctx(), "anime", mediaID)
	require.NoError(t, err)
	require.Len(t, forMedia, 1)
	assert.Equal(t, "h2", forMedia[0].Hash)

	// A retired id's record feeds no merge: it drops out of ForMedia.
	require.NoError(t, ids.Retire(ctx(), "anime", "anilist", "1"))
	forMedia, err = repo.ForMedia(ctx(), "anime", mediaID)
	require.NoError(t, err)
	assert.Empty(t, forMedia, "retired")
}

func TestFieldProvenanceRepository(t *testing.T) {
	resetCatalog(t)
	repo := field_provenance.NewFieldProvenanceRepository(database)
	id := "11111111-1111-1111-1111-111111111111"

	ok, err := repo.Set(ctx(), "anime", id, "synopsis", "anilist")
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = repo.Set(ctx(), "anime", id, "synopsis", "myanimelist")
	require.NoError(t, err)
	assert.True(t, ok)

	require.NoError(t, repo.SetLocked(ctx(), "anime", id, "synopsis", "admin", true))
	ok, err = repo.Set(ctx(), "anime", id, "synopsis", "anilist")
	require.NoError(t, err)
	assert.False(t, ok, "locked")

	rows, err := repo.ForMedia(ctx(), "anime", id)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "myanimelist", rows[0].Source, "SetLocked on an existing row keeps its source")
	assert.True(t, rows[0].Locked)
	lockedBy := func() *string {
		return rawString(t, `SELECT locked_by FROM field_provenance WHERE media_kind = 'anime' AND media_id = ? AND field = 'synopsis'`, id)
	}
	require.NotNil(t, lockedBy())
	assert.Equal(t, field_provenance.LockedByScraper, *lockedBy(), "a lock made here names the scraper")
	assert.Equal(t, field_provenance.LockedByScraper, *rows[0].LockedBy)

	// Locked again while locked (an admin's lock, from scraper-api): who
	// locked it stays.
	require.NoError(t, database.DB.Exec(`UPDATE field_provenance SET locked_by = 'admin@weeb.vip' WHERE media_kind = 'anime' AND media_id = ? AND field = 'synopsis'`, id).Error)
	require.NoError(t, repo.SetLocked(ctx(), "anime", id, "synopsis", "admin", true))
	assert.Equal(t, "admin@weeb.vip", *lockedBy(), "an existing lock keeps its locked_by")

	require.NoError(t, repo.SetLocked(ctx(), "anime", id, "synopsis", "admin", false))
	assert.Nil(t, lockedBy(), "unlocking clears who locked it")
	ok, err = repo.Set(ctx(), "anime", id, "synopsis", "anilist")
	require.NoError(t, err)
	assert.True(t, ok)

	require.NoError(t, repo.SetLocked(ctx(), "work", id, "volumes", "admin", true))
	rows, err = repo.ForMedia(ctx(), "work", id)
	require.NoError(t, err)
	assert.Equal(t, "admin", rows[0].Source, "a new locked row takes the source given")
}

func TestCatalogServiceMethods(t *testing.T) {
	resetCatalog(t)
	svc := newAnimeService()
	works := newWorkService()
	linkSvc := links.NewLinkService(linkrepo.NewMyanimelistLinkRepository(database))

	a, err := svc.Create(ctx(), &anime.Anime{TitleEn: ptr("Same Title"), MalID: ptr(7), Type: ptr("TV"), Status: ptr("")})
	require.NoError(t, err)
	b, err := svc.Create(ctx(), &anime.Anime{TitleEn: ptr("Same Title")})
	require.NoError(t, err)
	assert.NotEqual(t, a.ID, b.ID, "Create never matches by title")
	assert.Nil(t, a.Status, "empty values dropped")

	found, err := svc.FindByMalID(ctx(), 7)
	require.NoError(t, err)
	assert.Equal(t, a.ID, found.ID)
	none, err := svc.FindByMalID(ctx(), 8)
	require.NoError(t, err)
	assert.Nil(t, none)

	require.NoError(t, svc.UpdateFields(ctx(), a.ID, map[string]any{"synopsis": "S", "episodes": 12}))
	got, err := svc.FindByID(ctx(), a.ID)
	require.NoError(t, err)
	assert.Equal(t, "S", *got.Synopsis)
	assert.Equal(t, 12, *got.Episodes)
	assert.True(t, got.UpdatedAt.After(a.UpdatedAt) || got.UpdatedAt.Equal(a.UpdatedAt))

	w, err := works.Create(ctx(), &work.Work{TitleEn: ptr("Berserk"), MalID: ptr(2)})
	require.NoError(t, err)
	assert.Equal(t, work.TypeManga, *w.Type, "column default")
	require.NoError(t, works.UpdateFields(ctx(), w.ID, map[string]any{"volumes": 42}))
	w2, err := works.FindByID(ctx(), w.ID)
	require.NoError(t, err)
	assert.Equal(t, 42, *w2.Volumes)

	_, err = linkSvc.Record(ctx(), linkrepo.UpsertInput{Type: linkrepo.RecordAnime, Name: "FMA:B", Link: "https://myanimelist.net/anime/5114/Fullmetal_Alchemist__Brotherhood", AnimeID: a.ID})
	require.NoError(t, err)
	_, err = linkSvc.Record(ctx(), linkrepo.UpsertInput{Type: linkrepo.RecordAnime, Name: "Other", Link: "https://myanimelist.net/anime/51140/Other", AnimeID: b.ID})
	require.NoError(t, err)
	_, err = linkSvc.Record(ctx(), linkrepo.UpsertInput{Type: linkrepo.RecordManga, Name: "Berserk", Link: "https://myanimelist.net/manga/2", RecordID: w.ID})
	require.NoError(t, err)
	_, err = linkSvc.Record(ctx(), linkrepo.UpsertInput{Type: linkrepo.RecordManga, Name: "Unresolved", Link: "https://myanimelist.net/manga/3/Unresolved"})
	require.NoError(t, err)

	first := func(kind linkrepo.RecordType, id int) string {
		rs, err := linkSvc.MalIDTargets(ctx(), kind, id)
		require.NoError(t, err)
		if len(rs) == 0 {
			return ""
		}
		return rs[0].RecordID
	}
	assert.Equal(t, a.ID, first(linkrepo.RecordAnime, 5114))
	assert.Equal(t, w.ID, first(linkrepo.RecordManga, 2))
	assert.Empty(t, first(linkrepo.RecordManga, 3), "an unresolved link is no match")
	assert.Empty(t, first(linkrepo.RecordAnime, 511), "5114 and 51140 are not 511")
}

type recordingTagger struct{ calls []string }

func (r *recordingTagger) SetSourceTags(_ context.Context, kind taxonomy.MediaKind, id, source string, tags []taxonomy.SourceTag) error {
	r.calls = append(r.calls, fmt.Sprintf("%s/%s/%s/%d", kind, id, source, len(tags)))
	return nil
}

// fakeAniList serves the recorded id_in answer (FMA:B 5114 and One Piece 21).
func fakeAniList(t *testing.T) (*httptest.Server, *int) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "..", "catalog", "anilist", "testdata", "by_ids_5114_21.json"))
	require.NoError(t, err)
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		q, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(q), "id_in") {
			t.Errorf("unexpected query: %s", q)
		}
		w.Header().Set("X-RateLimit-Limit", "90")
		w.Header().Set("X-RateLimit-Remaining", "89")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &requests
}

func TestAniListSyncEndToEnd(t *testing.T) {
	resetCatalog(t)
	animeSvc := newAnimeService()
	works := newWorkService()
	linkSvc := links.NewLinkService(linkrepo.NewMyanimelistLinkRepository(database))
	data := newCatalogData()
	tagger := &recordingTagger{}
	log := logger.New(logger.LevelError, io.Discard)
	pipeline := catalog.NewPipeline(data, &catalog.ServiceMedia{Anime: animeSvc, Works: works, Links: linkSvc}, tagger, log)

	// FMA:B as the MAL scraper stored it; One Piece is not ours yet.
	mal, err := animeSvc.UpsertWithMyAnimeListLink(ctx(), &anime.Anime{
		TitleEn:   ptr("Fullmetal Alchemist: Brotherhood"),
		TitleJp:   ptr("鋼の錬金術師 FULLMETAL ALCHEMIST"),
		Synopsis:  ptr("MAL's synopsis"),
		Episodes:  ptr(64),
		Duration:  ptr("24 min. per ep."),
		Status:    ptr("Finished Airing"),
		ImageURL:  ptr("https://cdn.myanimelist.net/images/anime/1208/94745.jpg"),
		StartDate: ptr(time.Date(2009, 4, 5, 0, 0, 0, 0, time.UTC)),
	}, "https://myanimelist.net/anime/5114/Fullmetal_Alchemist__Brotherhood", "Fullmetal Alchemist: Brotherhood")
	require.NoError(t, err)
	// An admin wrote the romaji title by hand.
	require.NoError(t, animeSvc.UpdateFields(ctx(), mal.ID, map[string]any{"title_romaji": "Hagaren FA (admin)"}))
	require.NoError(t, data.LockField(ctx(), "anime", mal.ID, "title_romaji", "admin", true))

	srv, requests := fakeAniList(t)
	client := anilist.NewClient(anilist.MaxPerMinute, log)
	client.Endpoint = srv.URL
	syncer := pipeline.Syncer(anilist.NewSource(client))
	opts := catalog.SyncOptions{Query: catalog.DiscoverQuery{Kind: taxonomy.MediaAnime}, IDs: []string{"5114", "21"}}

	// A dry run writes nothing.
	dry := opts
	dry.DryRun = true
	sum, err := syncer.Run(ctx(), dry)
	require.NoError(t, err)
	assert.Equal(t, catalog.Summary{Seen: 2, Created: 1, Matched: 1, Changed: 1}, sum)
	assert.Zero(t, rawInt(t, `SELECT count(*) FROM external_id`))
	assert.Zero(t, rawInt(t, `SELECT count(*) FROM source_record`))
	assert.Zero(t, rawInt(t, `SELECT count(*) FROM field_provenance WHERE NOT locked`))
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime`))

	sum, err = syncer.Run(ctx(), opts)
	require.NoError(t, err)
	assert.Equal(t, catalog.Summary{Seen: 2, Created: 1, Matched: 1, Changed: 1}, sum)

	// FMA:B: matched through the MAL link, merged by precedence.
	fma, err := animeSvc.FindByID(ctx(), mal.ID)
	require.NoError(t, err)
	assert.Equal(t, "Hagaren FA (admin)", *fma.TitleRomaji, "locked")
	assert.True(t, strings.HasPrefix(*fma.Synopsis, `"In order for something to be obtained`), "AniList's synopsis wins")
	assert.NotContains(t, *fma.Synopsis, "<br>")
	assert.Equal(t, 64, *fma.Episodes, "MAL first for episodes")
	assert.Equal(t, "24 min. per ep.", *fma.Duration)
	assert.Equal(t, "Finished Airing", *fma.Status)
	assert.Contains(t, *fma.ImageURL, "anilist.co", "the larger cover")
	assert.Equal(t, "2010-07-04", fma.EndDate.UTC().Format("2006-01-02"))

	prov := map[string]string{}
	rows, err := data.Provenance(ctx(), "anime", mal.ID)
	require.NoError(t, err)
	for _, p := range rows {
		prov[p.Field] = p.Source
	}
	assert.Equal(t, map[string]string{
		"title_romaji": "admin", "title_en": "anilist", "title_jp": "anilist", "synopsis": "anilist",
		"start_date": "anilist", "end_date": "anilist", "status": "anilist",
		"episodes": "myanimelist", "duration": "myanimelist", "image_url": "anilist",
	}, prov)

	// One Piece: created, with its MAL id.
	var onePieceID string
	require.NoError(t, database.DB.Raw(`SELECT media_id FROM external_id WHERE source = 'anilist' AND source_id = '21'`).Row().Scan(&onePieceID))
	op, err := animeSvc.FindByID(ctx(), onePieceID)
	require.NoError(t, err)
	assert.Equal(t, 21, *op.MalID)
	assert.Equal(t, "TV", *op.Type)
	assert.Equal(t, "ONE PIECE", *op.TitleEn)
	assert.NotNil(t, op.URLSlug, "slug trigger ran")
	assert.Equal(t, "Currently Airing", *op.Status)
	assert.Equal(t, "1999-10-20", op.StartDate.UTC().Format("2006-01-02"))
	assert.Equal(t, "anilist", *rawString(t, `SELECT source FROM field_provenance WHERE media_id = ? AND field = 'status'`, onePieceID),
		"a title AniList created is AniList's")

	type ext struct{ Source, SourceID, MediaID, MatchedBy string }
	var exts []ext
	require.NoError(t, database.DB.Raw(`SELECT source, source_id, media_id::text AS media_id, matched_by FROM external_id ORDER BY source, source_id`).Scan(&exts).Error)
	assert.Equal(t, []ext{
		{"anilist", "21", onePieceID, "source"},
		{"anilist", "5114", mal.ID, "source"},
		{"myanimelist", "21", onePieceID, "crossref"},
		{"myanimelist", "5114", mal.ID, "crossref"},
	}, exts)
	assert.Equal(t, int64(2), rawInt(t, `SELECT count(*) FROM source_record WHERE length(hash) = 64 AND payload->>'idMal' IS NOT NULL`))
	assert.Len(t, tagger.calls, 2)

	// Again: same payloads, nothing to do.
	tagger.calls = nil
	sum, err = syncer.Run(ctx(), opts)
	require.NoError(t, err)
	assert.Equal(t, catalog.Summary{Seen: 2, Unchanged: 2}, sum)
	assert.Empty(t, tagger.calls)
	assert.Equal(t, int64(2), rawInt(t, `SELECT count(*) FROM anime`))
	assert.Equal(t, 3, *requests)
}

// Retiring or removing a title's id drops that source's unlocked
// provenance on the title, unless another live id of the source remains.
func TestRetiringAnIDClearsItsProvenance(t *testing.T) {
	resetCatalog(t)
	svc := newCatalogData()
	w := "11111111-1111-1111-1111-111111111111"
	link := func(id string) {
		_, err := svc.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "work", Source: "mangaupdates", SourceID: id, MediaID: w})
		require.NoError(t, err)
	}
	sources := func() map[string]string {
		rows, err := svc.Provenance(ctx(), "work", w)
		require.NoError(t, err)
		out := map[string]string{}
		for _, p := range rows {
			out[p.Field] = p.Source
		}
		return out
	}
	link("1")
	require.NoError(t, svc.SetProvenance(ctx(), "work", w, "status", "mangaupdates"))
	require.NoError(t, svc.SetProvenance(ctx(), "work", w, "title_en", "myanimelist"))
	require.NoError(t, svc.LockField(ctx(), "work", w, "volumes", "mangaupdates", true))

	require.NoError(t, svc.SoftRetireExternalID(ctx(), "work", "mangaupdates", "1"))
	assert.Equal(t, map[string]string{"title_en": "myanimelist", "volumes": "mangaupdates"}, sources(), "locked rows stay")

	// Removed while another live mangaupdates id remains: kept.
	link("2")
	link("3")
	require.NoError(t, svc.SetProvenance(ctx(), "work", w, "status", "mangaupdates"))
	ok, err := svc.RetireExternalID(ctx(), "work", "mangaupdates", "2")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "mangaupdates", sources()["status"])
	ok, err = svc.RetireExternalID(ctx(), "work", "mangaupdates", "3")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.NotContains(t, sources(), "status")
}
