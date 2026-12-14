//go:build integration

package dbtest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	animeservice "github.com/weeb-vip/anime-scraper-go/internal/services/anime"
	workservice "github.com/weeb-vip/anime-scraper-go/internal/services/work"
)

// anime.mal_id is unique, as work.mal_id is.
func TestAnimeMalIDIsUnique(t *testing.T) {
	reset(t)
	repo := anime.NewAnimeRepository(database)
	_, err := repo.Insert(ctx(), &anime.Anime{MalID: ptr(4242), TitleEn: ptr("First")})
	require.NoError(t, err)
	_, err = repo.Insert(ctx(), &anime.Anime{MalID: ptr(4242), TitleEn: ptr("Second")})
	require.ErrorIs(t, err, anime.ErrMalIDTaken)
	_, err = repo.InsertAt(ctx(), &anime.Anime{ID: uuid.NewString(), MalID: ptr(4242), TitleEn: ptr("Third")})
	require.ErrorIs(t, err, anime.ErrMalIDTaken)
	// Rows with no MAL id are not constrained.
	for i := 0; i < 2; i++ {
		_, err = repo.Insert(ctx(), &anime.Anime{TitleEn: ptr("No MAL id")})
		require.NoError(t, err)
	}
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime WHERE mal_id = 4242`))
}

// The migration refuses to run over duplicates, naming them, instead of
// skipping the index; once they are merged it creates it.
func TestAnimeMalIDUniqueMigrationFailsOnDuplicates(t *testing.T) {
	reset(t)
	up, err := os.ReadFile(filepath.Join("..", "..", "..", "db", "migrations", "1797177600004_anime_mal_id_unique.up.sql"))
	require.NoError(t, err)
	down, err := os.ReadFile(filepath.Join("..", "..", "..", "db", "migrations", "1797177600004_anime_mal_id_unique.down.sql"))
	require.NoError(t, err)
	require.NoError(t, database.DB.Exec(string(down)).Error)
	t.Cleanup(func() {
		reset(t)
		require.NoError(t, database.DB.Exec(string(up)).Error)
	})

	require.NoError(t, database.DB.Exec(`INSERT INTO anime (id, title_en, mal_id) VALUES
		(uuid_generate_v4(), 'Old', 60525), (uuid_generate_v4(), 'New', 60525),
		(uuid_generate_v4(), 'Alone', 1), (uuid_generate_v4(), 'None', NULL), (uuid_generate_v4(), 'None', NULL)`).Error)
	err = database.DB.Exec(string(up)).Error
	require.Error(t, err)
	assert.Contains(t, err.Error(), "anime.mal_id has duplicates")
	assert.Contains(t, err.Error(), "60525 (2 rows)")
	assert.NotContains(t, err.Error(), " 1 (")
	assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM pg_indexes WHERE indexname = 'IDX_anime_mal_id_unique'`))
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM pg_indexes WHERE indexname = 'IDX_anime_mal_id'`), "nothing dropped")

	require.NoError(t, database.DB.Exec(`DELETE FROM anime WHERE title_en = 'New'`).Error)
	require.NoError(t, database.DB.Exec(string(up)).Error)
	require.NoError(t, database.DB.Exec(string(up)).Error, "idempotent")
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM pg_indexes WHERE indexname = 'IDX_anime_mal_id_unique'`))
	assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM pg_indexes WHERE indexname = 'IDX_anime_mal_id'`))
}

// The 2026-12-12 duplicates: MAL renamed a title's URL slug, and the Node
// scraper (anime_scraper 1.25.0, still the admin panel's seasonal image)
// matched only the exact URL, so it inserted a second row with the same
// mal_id. The Go scrape matches the row by its older link and by mal_id.
func TestMALScrapeUnderANewSlugFindsTheRow(t *testing.T) {
	resetCatalog(t)
	newSlug := "https://myanimelist.net/anime/5114/Hagane_no_Renkinjutsushi__Fullmetal_Alchemist"
	h := newMALHarness(t, map[string]string{newSlug: "anime-5114-fmab.html"})
	old, err := h.anime.Create(ctx(), &anime.Anime{MalID: ptr(5114), TitleEn: ptr("Fullmetal Alchemist: Brotherhood")})
	require.NoError(t, err)
	_, err = linkrepo.NewMyanimelistLinkRepository(database).Upsert(ctx(), linkrepo.UpsertInput{
		Name: "Fullmetal Alchemist: Brotherhood", Link: fmabMalURL, Type: linkrepo.RecordAnime, AnimeID: old.ID})
	require.NoError(t, err)

	h.scrapeAnime(t, newSlug)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime`))
	r, err := h.links.Resolve(ctx(), newSlug)
	require.NoError(t, err)
	assert.Equal(t, old.ID, r.RecordID)

	// Without the older link, mal_id alone finds it.
	resetCatalog(t)
	old, err = h.anime.Create(ctx(), &anime.Anime{MalID: ptr(5114), TitleEn: ptr("Fullmetal Alchemist: Brotherhood")})
	require.NoError(t, err)
	h.scrapeAnime(t, newSlug)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime`))
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime WHERE id = ? AND mal_id = 5114`, old.ID))
}

// The row external_id names for the MAL id is not the one holding the
// mal_id (a legacy duplicate): the scrape updates the matched row without
// writing a second mal_id -- before, it wrote one, making the duplicate the
// unique index refuses -- and succeeds on every run.
func TestMALScrapeWithMalIDHeldElsewhere(t *testing.T) {
	resetCatalog(t)
	h := newMALHarness(t, map[string]string{fmabMalURL: "anime-5114-fmab.html"})
	holder, err := h.anime.Create(ctx(), &anime.Anime{TitleEn: ptr("FMA:B (old MAL row)"), MalID: ptr(5114)})
	require.NoError(t, err)
	fresh, err := h.anime.Create(ctx(), &anime.Anime{TitleEn: ptr("FMA:B (AniList)")})
	require.NoError(t, err)
	_, err = h.data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "5114", MediaID: fresh.ID, MatchedBy: "crossref"})
	require.NoError(t, err)

	for i := 0; i < 2; i++ {
		h.scrapeAnime(t, fmabMalURL)
	}
	assert.Contains(t, h.logs.String(), "held by anime "+holder.ID)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime WHERE mal_id = 5114`))
	assert.Nil(t, rawString(t, `SELECT mal_id::text FROM anime WHERE id = ?`, fresh.ID))
	got, err := h.anime.FindByID(ctx(), fresh.ID)
	require.NoError(t, err)
	assert.NotNil(t, got.Episodes, "the matched row is updated")
	r, err := h.links.Resolve(ctx(), fmabMalURL)
	require.NoError(t, err)
	assert.Equal(t, fresh.ID, r.RecordID)
}

// claimRace runs before ahead of the first ClaimMalID: another writer
// taking the MAL id between the scrape's insert of a new row and its claim.
type claimRace struct {
	animeservice.AnimeServiceImpl
	before func()
}

func (c *claimRace) ClaimMalID(ctx context.Context, id string, malID int) (string, error) {
	if c.before != nil {
		c.before()
		c.before = nil
	}
	return c.AnimeServiceImpl.ClaimMalID(ctx, id, malID)
}

// Another row takes the MAL id between this scrape's insert and its claim:
// the scrape's new row is dropped, its link moved to the holder, and the
// item fails -- before the merge, so nothing in the catalog (external_id,
// provenance) names the dropped row. Before, the claim came after the merge
// had committed the MAL external_id and provenance for the dropped row.
// The retry scrapes onto the holder.
func TestMALScrapeCreatedRowLosesTheClaim(t *testing.T) {
	resetCatalog(t)
	h := newMALHarness(t, map[string]string{fmabMalURL: "anime-5114-fmab.html"})
	var rival string
	h.deps.Anime = &claimRace{AnimeServiceImpl: h.anime, before: func() {
		a, err := anime.NewAnimeRepository(database).Insert(ctx(), &anime.Anime{MalID: ptr(5114), TitleEn: ptr("FMA:B (other)")})
		require.NoError(t, err)
		rival = a.ID
	}}
	err := h.scrapeAnimeErr(fmabMalURL)
	require.ErrorContains(t, err, "MAL anime 5114 is held by anime "+rival)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime`), "only the holder is left")
	assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM external_id WHERE media_id <> ?`, rival), "nothing names the dropped row")
	assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM field_provenance WHERE media_id <> ?`, rival))
	r, err := h.links.Resolve(ctx(), fmabMalURL)
	require.NoError(t, err)
	assert.Equal(t, rival, r.RecordID, "the link moved to the holder")

	h.deps.Anime = h.anime
	h.scrapeAnime(t, fmabMalURL)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime`))
	assert.Equal(t, "myanimelist", provenance(t, h.data, "anime", rival)["synopsis"])
	e, err := h.data.FindExternalID(ctx(), "anime", "myanimelist", "5114")
	require.NoError(t, err)
	assert.Equal(t, rival, e.MediaID)
}

// workClaimRace is claimRace for works.
type workClaimRace struct {
	workservice.WorkServiceImpl
	before func()
}

func (c *workClaimRace) ClaimMalID(ctx context.Context, id string, malID int) (string, error) {
	if c.before != nil {
		c.before()
		c.before = nil
	}
	return c.WorkServiceImpl.ClaimMalID(ctx, id, malID)
}

// insertsRivalFirst inserts another row with the same mal_id just before
// the scrape's own insert: another worker winning the race after the match.
type insertsRivalFirst struct {
	anime.Repository
	rival string
}

func (r *insertsRivalFirst) Insert(ctx context.Context, in *anime.Anime) (*anime.Anime, error) {
	if r.rival == "" && in.MalID != nil {
		a, err := r.Repository.Insert(ctx, &anime.Anime{MalID: in.MalID, TitleEn: ptr("rival")})
		if err != nil {
			return nil, err
		}
		r.rival = a.ID
	}
	return r.Repository.Insert(ctx, in)
}

// Writing every column (mal_id included) and losing the insert to another
// worker: the winner's row is the match, updated, not an error.
func TestUpsertFromMyAnimeListLosingInsertRaceUpdatesTheHolder(t *testing.T) {
	reset(t)
	repo := &insertsRivalFirst{Repository: anime.NewAnimeRepository(database)}
	svc := newAnimeService().(*animeservice.AnimeService)
	svc.Anime = repo
	res, err := svc.UpsertFromMyAnimeList(ctx(), &anime.Anime{TitleEn: ptr("Mine"), Episodes: ptr(64)}, fmabMalURL, "FMA:B", nil)
	require.NoError(t, err)
	assert.False(t, res.Created)
	assert.Equal(t, animeservice.MatchedByMalID, res.MatchedBy)
	assert.Equal(t, repo.rival, res.Anime.ID)
	assert.Equal(t, 64, *res.Anime.Episodes)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime`))
	r, err := linkrepo.NewMyanimelistLinkRepository(database).FindByLink(ctx(), fmabMalURL)
	require.NoError(t, err)
	assert.Equal(t, repo.rival, r.RowTarget())
}

// The same, matched by a link while another row holds the mal_id: the
// matched row is updated without it and MalIDHeldBy names the holder.
func TestUpsertFromMyAnimeListLeavesAHeldMalID(t *testing.T) {
	reset(t)
	svc := newAnimeService()
	holder, err := svc.Create(ctx(), &anime.Anime{MalID: ptr(5114), TitleEn: ptr("Holder")})
	require.NoError(t, err)
	linked, err := svc.Create(ctx(), &anime.Anime{TitleEn: ptr("Linked")})
	require.NoError(t, err)
	_, err = linkrepo.NewMyanimelistLinkRepository(database).Upsert(ctx(), linkrepo.UpsertInput{
		Name: "FMA:B", Link: fmabMalURL, Type: linkrepo.RecordAnime, AnimeID: linked.ID})
	require.NoError(t, err)

	res, err := svc.UpsertFromMyAnimeList(ctx(), &anime.Anime{TitleEn: ptr("FMA:B"), Episodes: ptr(64)}, fmabMalURL, "FMA:B", nil)
	require.NoError(t, err)
	assert.Equal(t, linked.ID, res.Anime.ID)
	assert.Equal(t, holder.ID, res.MalIDHeldBy)
	assert.Nil(t, res.Anime.MalID)
	assert.Equal(t, 64, *res.Anime.Episodes)
}

// Another row takes the mal_id between UpsertFromMyAnimeList's holder
// check and its update of the row it matched by link, inside a title's
// transaction: the update's violation is answered in a savepoint and the
// matched row is updated without the mal_id (MalIDHeldBy). Before, the
// update failed on the unique index.
func TestUpsertFromMyAnimeListUpdateLosingTheMalID(t *testing.T) {
	reset(t)
	outside := anime.NewAnimeRepository(database)
	linked, err := outside.Insert(ctx(), &anime.Anime{TitleEn: ptr("Linked")})
	require.NoError(t, err)
	_, err = linkrepo.NewMyanimelistLinkRepository(database).Upsert(ctx(), linkrepo.UpsertInput{
		Name: "FMA:B", Link: fmabMalURL, Type: linkrepo.RecordAnime, AnimeID: linked.ID})
	require.NoError(t, err)
	var holder string
	hooked := hookedDB(t, func(sql string) bool { return strings.HasPrefix(sql, `UPDATE "anime"`) }, func() {
		a, err := outside.Insert(ctx(), &anime.Anime{TitleEn: ptr("Holder"), MalID: ptr(5114)})
		require.NoError(t, err)
		holder = a.ID
	})

	var res *animeservice.MalUpsert
	err = catalog.TxOn(hooked, catalogReposOn)(context.Background(), func(r catalog.Repos) error {
		var err error
		res, err = r.Media.(*catalog.ServiceMedia).Anime.UpsertFromMyAnimeList(ctx(),
			&anime.Anime{TitleEn: ptr("FMA:B"), Episodes: ptr(64)}, fmabMalURL, "FMA:B", nil)
		return err
	})
	require.NoError(t, err)
	require.NotEmpty(t, holder, "the race happened")
	assert.Equal(t, linked.ID, res.Anime.ID)
	assert.Equal(t, holder, res.MalIDHeldBy)
	assert.Nil(t, res.Anime.MalID)
	assert.Equal(t, 64, *res.Anime.Episodes)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime WHERE mal_id = 5114`))
}

// The same race on the work side.
func TestWorkUpsertFromMyAnimeListUpdateLosingTheMalID(t *testing.T) {
	resetCatalog(t)
	outside := work.NewWorkRepository(database)
	mine, err := outside.Insert(ctx(), &work.Work{TitleEn: ptr("Mine")})
	require.NoError(t, err)
	_, err = newCatalogData().LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "work", Source: "myanimelist", SourceID: "267", MediaID: mine.ID, MatchedBy: "crossref"})
	require.NoError(t, err)
	var holder string
	hooked := hookedDB(t, func(sql string) bool { return strings.HasPrefix(sql, `UPDATE "work"`) }, func() {
		w, err := outside.Insert(ctx(), &work.Work{TitleEn: ptr("Holder"), MalID: ptr(267)})
		require.NoError(t, err)
		holder = w.ID
	})

	var res *workservice.WorkUpsert
	err = catalog.TxOn(hooked, catalogReposOn)(context.Background(), func(r catalog.Repos) error {
		var err error
		res, err = r.Media.(*catalog.ServiceMedia).Works.UpsertFromMyAnimeList(ctx(),
			&work.Work{TitleEn: ptr("Hellsing"), MalID: ptr(267), Chapters: ptr(95)}, "https://myanimelist.net/manga/267/Hellsing", nil)
		return err
	})
	require.NoError(t, err)
	require.NotEmpty(t, holder, "the race happened")
	assert.Equal(t, mine.ID, res.Work.ID)
	assert.Equal(t, holder, res.MalIDHeldBy)
	assert.Nil(t, res.Work.MalID)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM work WHERE mal_id = 267`))
}
