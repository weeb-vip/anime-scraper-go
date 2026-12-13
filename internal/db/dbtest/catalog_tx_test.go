//go:build integration

package dbtest

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/anilist"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/mangaupdates"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/field_provenance"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
	taxonomysvc "github.com/weeb-vip/anime-scraper-go/internal/services/taxonomy"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// countingProgress snapshots the pool's counts around each title.
type countingProgress struct {
	pool   *countingPool
	titles map[string]txCounts
	errs   map[string]error
}

func (p *countingProgress) Begin(ctx context.Context, rec *catalog.Record) (context.Context, func(error)) {
	p.pool.reset()
	return ctx, func(err error) {
		p.titles[rec.Ref.SourceID] = p.pool.counts()
		p.errs[rec.Ref.SourceID] = err
	}
}

// productionPipeline is the sync pipeline as app.go wires it (the real
// tagger), with or without the per-title transaction.
func productionPipeline(withTx bool) (*catalog.Pipeline, catalog.Data) {
	data := newCatalogData()
	media := &catalog.ServiceMedia{
		Anime: newAnimeService(), Works: newWorkService(),
		Links: links.NewLinkService(linkrepo.NewMyanimelistLinkRepository(database)),
	}
	tags := taxonomysvc.NewTaxonomyService(taxonomysvc.NewStore(database))
	p := catalog.NewPipeline(data, media, tags, logger.New(logger.LevelError, io.Discard))
	if withTx {
		p.Tx = catalogTx()
	}
	return p, data
}

func fakeAniListSyncer(t *testing.T, p *catalog.Pipeline) *catalog.Syncer {
	t.Helper()
	srv, _ := fakeAniList(t)
	client := anilist.NewClient(anilist.MaxPerMinute, logger.New(logger.LevelError, io.Discard))
	client.Endpoint = srv.URL
	return p.Syncer(anilist.NewSource(client))
}

var syncBoth = catalog.SyncOptions{Query: catalog.DiscoverQuery{Kind: taxonomy.MediaAnime}, IDs: []string{"5114", "21"}}

// syncCommits syncs FMA:B (matched to the MAL scrape's row) and One Piece
// (created) and returns each title's transactions.
func syncCommits(t *testing.T, withTx bool) map[string]txCounts {
	t.Helper()
	resetCatalog(t)
	resetTaxonomy(t)
	pool := countTransactions(t)
	p, _ := productionPipeline(withTx)
	_, err := newAnimeService().UpsertWithMyAnimeListLink(ctx(), &anime.Anime{
		TitleEn: ptr("Fullmetal Alchemist: Brotherhood"), Synopsis: ptr("MAL's synopsis"), Episodes: ptr(64),
	}, fmabMalURL, "Fullmetal Alchemist: Brotherhood")
	require.NoError(t, err)

	s := fakeAniListSyncer(t, p)
	prog := &countingProgress{pool: pool, titles: map[string]txCounts{}, errs: map[string]error{}}
	s.Progress = prog
	sum, err := s.Run(ctx(), syncBoth)
	require.NoError(t, err)
	require.Equal(t, catalog.Summary{Seen: 2, Created: 1, Matched: 1, Changed: 1}, sum)
	for id, err := range prog.errs {
		require.NoError(t, err, id)
	}
	return prog.titles
}

// mergeCommits is one MAL ScrapeMerge.Merge of new values into FMA:B.
func mergeCommits(t *testing.T, withTx bool) txCounts {
	t.Helper()
	resetCatalog(t)
	h := newMALHarness(t, map[string]string{fmabMalURL: "anime-5114-fmab.html"})
	h.scrapeAnime(t, fmabMalURL)
	id := *rawString(t, `SELECT media_id FROM external_id WHERE source = 'myanimelist' AND source_id = '5114'`)

	pool := countTransactions(t)
	sm := catalog.NewScrapeMerge(newCatalogData(), &catalog.ServiceMedia{Anime: newAnimeService(), Works: newWorkService(), Links: h.links},
		logger.New(logger.LevelError, io.Discard))
	if withTx {
		sm.Tx = catalogTx()
	}
	rec := &catalog.Record{Ref: catalog.Ref{Kind: taxonomy.MediaAnime, Source: taxonomy.SourceMyAnimeList, SourceID: "5114"}, URL: fmabMalURL}
	plan, err := sm.Merge(ctx(), id, rec, catalog.Values{
		catalog.FieldSynopsis: "changed", catalog.FieldEpisodes: 65, catalog.FieldStatus: "Currently Airing",
		catalog.FieldDuration: "23 min. per ep.",
	}, false)
	require.NoError(t, err)
	require.NotEmpty(t, plan.Changes)
	return pool.counts()
}

// A title's catalog write is one transaction: one commit per title where
// it was a commit per statement (the slow part on a disk whose fsync is
// slow).
func TestCatalogWriteIsOneCommitPerTitle(t *testing.T) {
	before := syncCommits(t, false)
	after := syncCommits(t, true)
	for _, id := range []string{"5114", "21"} {
		b, a := before[id], after[id]
		t.Logf("anilist %s: before %d commits (%d writing), after %d commits (%d writing)",
			id, b.Commits(), b.WriteCommits(), a.Commits(), a.WriteCommits())
		assert.Greater(t, b.WriteCommits(), 1, id)
		assert.Equal(t, 1, a.Commits(), "anilist %s: %+v", id, a)
		assert.Equal(t, 1, a.WriteCommits(), id)
		assert.Zero(t, a.RolledBack, id)
	}

	b, a := mergeCommits(t, false), mergeCommits(t, true)
	t.Logf("myanimelist merge: before %d commits (%d writing), after %d commits (%d writing)",
		b.Commits(), b.WriteCommits(), a.Commits(), a.WriteCommits())
	assert.Greater(t, b.WriteCommits(), 1)
	assert.Equal(t, 1, a.Commits(), "%+v", a)
	assert.Equal(t, 1, a.WriteCommits())
}

// muCommits syncs one MangaUpdates series already in the crosswalk (a
// matched title) and then a series MangaUpdates answers "gone" for, twice
// (counted, then retired), and returns the transactions of each run.
func muCommits(t *testing.T, withTx bool) (matched, goneOnce, goneTwice txCounts) {
	t.Helper()
	resetCatalog(t)
	resetTaxonomy(t)
	pool := countTransactions(t)
	p, data := productionPipeline(withTx)
	works := newWorkService()
	for title, id := range map[string]string{"One Piece": "55099564912", "Gone": "33333333333"} {
		w, err := works.Create(ctx(), &work.Work{TitleEn: ptr(title)})
		require.NoError(t, err)
		_, err = data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "work", Source: "mangaupdates", SourceID: id, MediaID: w.ID, MatchedBy: "crossref"})
		require.NoError(t, err)
	}
	srv := (&fakeAPI{}).server(t, map[string]string{
		"/v1/series/55099564912": "mangaupdates/testdata/series_55099564912.json",
		"/v1/series/33333333333": muGone,
	})
	log := logger.New(logger.LevelError, io.Discard)
	s := p.Syncer(mangaupdates.NewSource(testHTTPClient(mangaupdates.NewClient(0, log), srv.URL+"/v1"), nil))
	run := func(id string) txCounts {
		pool.reset()
		_, err := s.Run(ctx(), catalog.SyncOptions{Query: catalog.DiscoverQuery{Kind: taxonomy.MediaWork}, IDs: []string{id}})
		require.NoError(t, err)
		return pool.counts()
	}
	matched = run("55099564912")
	require.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM source_record WHERE source = 'mangaupdates'`))
	goneOnce = run("33333333333")
	goneTwice = run("33333333333")
	require.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM external_id WHERE source_id = '33333333333' AND retired_at IS NOT NULL`))
	return matched, goneOnce, goneTwice
}

// A MangaUpdates series is one transaction; the checked_at touch follows
// it on its own, so its failure can never undo the merge.
func TestMangaUpdatesSyncIsOneCommitPerTitle(t *testing.T) {
	bm, b1, b2 := muCommits(t, false)
	am, a1, a2 := muCommits(t, true)
	for _, c := range []struct {
		name   string
		before txCounts
		after  txCounts
		// commits after: the title's transaction, plus for a synced
		// series its checked_at touch once that committed.
		want int
	}{{"matched series", bm, am, 2}, {"gone once", b1, a1, 1}, {"gone twice (retired)", b2, a2, 1}} {
		t.Logf("mangaupdates %s: before %d commits (%d writing), after %d commits (%d writing)",
			c.name, c.before.Commits(), c.before.WriteCommits(), c.after.Commits(), c.after.WriteCommits())
		assert.Equal(t, c.want, c.after.Commits(), "%s: %+v", c.name, c.after)
		assert.Equal(t, c.want, c.after.WriteCommits(), c.name)
		assert.Equal(t, 1, c.after.Committed, "%s: one transaction", c.name)
	}
	assert.Greater(t, bm.WriteCommits(), 1)
	assert.Greater(t, b2.WriteCommits(), 1)
}

// SetMany writes every field in one statement and leaves a locked one.
func TestFieldProvenanceSetMany(t *testing.T) {
	resetCatalog(t)
	repo := field_provenance.NewFieldProvenanceRepository(database)
	id := "11111111-1111-1111-1111-111111111111"
	require.NoError(t, repo.SetLocked(ctx(), "anime", id, "synopsis", "admin", true))
	_, err := repo.Set(ctx(), "anime", id, "episodes", "myanimelist")
	require.NoError(t, err)

	n, err := repo.SetMany(ctx(), "anime", id, map[string]string{
		"synopsis": "anilist", "episodes": "anilist", "title_en": "anilist",
	})
	require.NoError(t, err)
	assert.Equal(t, 2, n, "the locked field is not written")
	rows, err := repo.ForMedia(ctx(), "anime", id)
	require.NoError(t, err)
	got := map[string]string{}
	for _, r := range rows {
		got[r.Field] = r.Source
	}
	assert.Equal(t, map[string]string{"synopsis": "admin", "episodes": "anilist", "title_en": "anilist"}, got)

	n, err = repo.SetMany(ctx(), "anime", id, nil)
	require.NoError(t, err)
	assert.Zero(t, n)
}

// refuseSourceRecords makes every source_record write fail in the
// database: the last write of a title's merge, after its columns,
// field_provenance, external_id and tags.
func refuseSourceRecords(t *testing.T) {
	t.Helper()
	require.NoError(t, database.DB.Exec(`CREATE OR REPLACE FUNCTION test_refuse_source_record() RETURNS trigger AS $$
		BEGIN RAISE EXCEPTION 'source_record refused'; END $$ LANGUAGE plpgsql`).Error)
	require.NoError(t, database.DB.Exec(`CREATE TRIGGER test_refuse_source_record BEFORE INSERT OR UPDATE ON source_record
		FOR EACH ROW EXECUTE FUNCTION test_refuse_source_record()`).Error)
	t.Cleanup(allowSourceRecords(t))
}

func allowSourceRecords(t *testing.T) func() {
	return func() {
		require.NoError(t, database.DB.Exec(`DROP TRIGGER IF EXISTS test_refuse_source_record ON source_record`).Error)
	}
}

// A title that fails mid-merge leaves nothing: no created row, no
// external_id, no provenance, no tags, no source_record, and a matched
// row's columns as they were. The failure is reported for that title, and
// the next run syncs it from scratch.
func TestAniListTitleFailingMidMergeLeavesNothing(t *testing.T) {
	resetCatalog(t)
	resetTaxonomy(t)
	p, _ := productionPipeline(true)
	fma, err := newAnimeService().UpsertWithMyAnimeListLink(ctx(), &anime.Anime{
		TitleEn: ptr("Fullmetal Alchemist: Brotherhood"), Synopsis: ptr("MAL's synopsis"), Episodes: ptr(64),
	}, fmabMalURL, "Fullmetal Alchemist: Brotherhood")
	require.NoError(t, err)
	refuseSourceRecords(t)

	s := fakeAniListSyncer(t, p)
	prog := &recordingProgressByID{ended: map[string]error{}}
	s.Progress = prog
	sum, err := s.Run(ctx(), syncBoth)
	require.NoError(t, err)
	assert.Equal(t, 2, sum.Failed)
	for _, id := range []string{"5114", "21"} {
		require.Error(t, prog.ended[id], id)
		assert.Contains(t, prog.ended[id].Error(), "source_record refused", id)
	}

	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime`), "One Piece's created row rolled back")
	assert.Equal(t, "MAL's synopsis", *rawString(t, `SELECT synopsis FROM anime WHERE id = ?`, fma.ID))
	for _, table := range []string{"external_id", "field_provenance", "source_record", "media_source_tag", "media_tag", "unmapped_tag"} {
		assert.Zero(t, rawInt(t, `SELECT count(*) FROM `+table), table)
	}

	allowSourceRecords(t)()
	sum, err = s.Run(ctx(), syncBoth)
	require.NoError(t, err)
	assert.Equal(t, catalog.Summary{Seen: 2, Created: 1, Matched: 1, Changed: 1}, sum)
	assert.Equal(t, int64(2), rawInt(t, `SELECT count(*) FROM source_record`))
	assert.NotZero(t, rawInt(t, `SELECT count(*) FROM field_provenance`))
	assert.NotZero(t, rawInt(t, `SELECT count(*) FROM media_source_tag`))
}

type recordingProgressByID struct{ ended map[string]error }

func (p *recordingProgressByID) Begin(ctx context.Context, rec *catalog.Record) (context.Context, func(error)) {
	return ctx, func(err error) { p.ended[rec.Ref.SourceID] = err }
}

// A MAL page whose merge fails writes none of the merge: no external_id,
// provenance or source_record (the page's own row write is the handler's,
// before the merge), and the item fails.
func TestMALMergeFailingMidwayLeavesNoPartialMerge(t *testing.T) {
	resetCatalog(t)
	h := newMALHarness(t, map[string]string{fmabMalURL: "anime-5114-fmab.html"})
	refuseSourceRecords(t)

	// Its own item (the retry is another).
	failing := &progress.ItemScope{ID: "failing"}
	c := progress.WithScope(context.Background(), failing)
	err := myanimelist.NewAnimePageScraper(h.deps).Handle(c, progress.Data{"url": fmabMalURL})
	require.ErrorContains(t, err, "source_record refused")
	assert.Equal(t, []string{"Rolled back myanimelist:anime:5114: none of its writes were kept"}, failing.Warnings())
	for _, table := range []string{"external_id", "field_provenance", "source_record"} {
		assert.Zero(t, rawInt(t, `SELECT count(*) FROM `+table), table)
	}

	// The retry merges it whole.
	allowSourceRecords(t)()
	h.scrapeAnime(t, fmabMalURL)
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM external_id`))
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM source_record`))
	assert.NotZero(t, rawInt(t, `SELECT count(*) FROM field_provenance`))
}
