package myanimelist

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	animerepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	workrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/services/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// Row ids are uuids: a link naming anything else names no row.
const (
	work25ID   = "25252525-2525-4525-8525-252525252525"
	anime270ID = "27027027-0270-4270-8270-270270270270"
)

type fakeMergeCall struct {
	mediaID string
	rec     *catalog.Record
	vals    catalog.Values
	isNew   bool
}

type fakeSetField struct {
	kind    taxonomy.MediaKind
	mediaID string
	source  string
	field   catalog.Field
	value   any
}

// fakeCatalog is catalog.ScrapeMerge as the handlers see it.
type fakeCatalog struct {
	merges   []fakeMergeCall
	sets     []fakeSetField
	mergeErr error
	// setPlan is what SetField answers (nil: MAL's value is written).
	setPlan *catalog.Plan
	// foreignOnce makes the first Merge find the MAL id owned elsewhere.
	foreignOnce string
	// foreignAlways makes every Merge find it owned elsewhere.
	foreignAlways string
}

func (c *fakeCatalog) MergedColumns(kind taxonomy.MediaKind) []string {
	return catalog.MergedColumns(kind)
}

func (c *fakeCatalog) Merge(_ context.Context, mediaID string, rec *catalog.Record, vals catalog.Values, isNew bool) (*catalog.Plan, error) {
	c.merges = append(c.merges, fakeMergeCall{mediaID, rec, vals, isNew})
	if c.foreignAlways != "" {
		return &catalog.Plan{Foreign: c.foreignAlways}, c.mergeErr
	}
	if c.foreignOnce != "" && len(c.merges) == 1 {
		return &catalog.Plan{Foreign: c.foreignOnce}, c.mergeErr
	}
	return &catalog.Plan{}, c.mergeErr
}

func (c *fakeCatalog) SetField(_ context.Context, kind taxonomy.MediaKind, mediaID, source string, f catalog.Field, v any) (*catalog.Plan, error) {
	c.sets = append(c.sets, fakeSetField{kind, mediaID, source, f, v})
	if c.setPlan != nil {
		return c.setPlan, nil
	}
	col := catalog.Column(kind, f)
	return &catalog.Plan{Changes: []catalog.Change{{Field: f, Column: col, New: v, Source: source}}}, nil
}

func TestAnimePageScraper_MergesThroughTheCatalog(t *testing.T) {
	h := newAPHarness(t, map[string]string{fmabURL + "?q=1": "anime-5114-fmab.html"})
	cat := &fakeCatalog{}
	h.deps.Catalog = cat
	h.anime.result.Created = true
	h.links.resolved["https://myanimelist.net/manga/25/Fullmetal_Alchemist"] = &linkrepo.Resolved{Type: linkrepo.RecordManga, RecordID: work25ID}
	h.works.live[work25ID] = true

	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.Data{"url": fmabURL + "?q=1"}); err != nil {
		t.Fatal(err)
	}

	up := h.anime.upserts[0]
	if !reflect.DeepEqual(up.skip, catalog.MergedColumns(taxonomy.MediaAnime)) {
		t.Errorf("skipped on update = %q, want the merged columns", up.skip)
	}
	if up.in.Ranking == nil || *up.in.Ranking != 2 || *up.in.Rating != "9.11" {
		t.Errorf("non-merged columns still go to the upsert: %+v", up.in)
	}

	if len(cat.merges) != 1 {
		t.Fatalf("merges = %d, want 1", len(cat.merges))
	}
	m := cat.merges[0]
	if m.mediaID != "anime-1" || !m.isNew {
		t.Errorf("merge into %q new=%v", m.mediaID, m.isNew)
	}
	wantRef := catalog.Ref{Kind: taxonomy.MediaAnime, Source: taxonomy.SourceMyAnimeList, SourceID: "5114"}
	if m.rec.Ref != wantRef || m.rec.URL != fmabURL {
		t.Errorf("record ref %+v url %q", m.rec.Ref, m.rec.URL)
	}
	if *m.rec.Status != "FINISHED" || *m.rec.Format != "TV" || *m.rec.Episodes != 64 || m.rec.DurationMin != nil {
		t.Errorf("record = %+v", m.rec)
	}
	wantRel := []catalog.Relation{{Type: "source", Ref: catalog.Ref{Kind: taxonomy.MediaWork, Source: taxonomy.SourceMyAnimeList, SourceID: "25"}}}
	if !reflect.DeepEqual(m.rec.Relations, wantRel) {
		t.Errorf("relations = %+v", m.rec.Relations)
	}
	// The values are exactly what the column would have held.
	if m.vals[catalog.FieldStatus] != "Finished Airing" || m.vals[catalog.FieldDuration] != "24 min. per ep." ||
		m.vals[catalog.FieldEpisodes] != 64 || m.vals[catalog.FieldTitleEn] != "Fullmetal Alchemist: Brotherhood" {
		t.Errorf("values = %+v", m.vals)
	}
	if d, _ := m.vals[catalog.FieldStartDate].(time.Time); !d.Equal(time.Date(2009, 4, 5, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("start date = %v", m.vals[catalog.FieldStartDate])
	}
	if img, _ := m.vals[catalog.FieldImage].(catalog.Image); img.URL == "" || img.Width != catalog.NominalImageWidth(taxonomy.SourceMyAnimeList) {
		t.Errorf("image = %+v", m.vals[catalog.FieldImage])
	}

	// The source work goes through the catalog, not straight to the column.
	wantSet := []fakeSetField{{taxonomy.MediaAnime, "anime-1", taxonomy.SourceMyAnimeList, catalog.FieldSourceWork, work25ID}}
	if !reflect.DeepEqual(cat.sets, wantSet) {
		t.Errorf("set fields = %+v", cat.sets)
	}
	if len(h.anime.sourceWork) != 0 {
		t.Errorf("source work written directly: %v", h.anime.sourceWork)
	}
	if w := h.scope.Warnings(); len(w) != 0 {
		t.Errorf("unexpected warnings: %q", w)
	}
}

func TestAnimePageScraper_MergeFailureFailsTheItem(t *testing.T) {
	h := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"})
	h.deps.Catalog = &fakeCatalog{mergeErr: errors.New("db down")}
	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.Data{"url": fmabURL}); err == nil {
		t.Fatal("want the merge error")
	}
	if len(h.records.urls) != 0 {
		t.Errorf("recorded a failed scrape: %q", h.records.urls)
	}
}

func TestAnimePageScraper_RepointedLinkIsInfoNotWarn(t *testing.T) {
	h := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"})
	h.anime.result.RepointedFrom = "anime-old"
	h.anime.result.MatchedBy = "external_id"
	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.Data{"url": fmabURL}); err != nil {
		t.Fatal(err)
	}
	if w := h.scope.Warnings(); len(w) != 0 {
		t.Errorf("warnings = %q: a state the scraper resolves itself is not partial", w)
	}
	want := "INFO [ScraperCommandModule] [item:anime:5114] Repointed MyAnimeList link " + fmabURL + " from anime anime-old to anime anime-1 (matched by external_id)"
	if !strings.Contains(h.log.String(), want) {
		t.Errorf("log lacks %q:\n%s", want, h.log.String())
	}
}

func TestMangaPageScraper_MergesThroughTheCatalog(t *testing.T) {
	h := newMangaHarness(t, map[string]string{hellsingURL: "manga-267-hellsing.html"})
	h.links.resolved["https://myanimelist.net/anime/270/Hellsing"] = &linkrepo.Resolved{Type: linkrepo.RecordAnime, RecordID: anime270ID}
	h.anime.sources[anime270ID] = "Manga"
	cat := &fakeCatalog{}
	h.deps.Catalog = cat

	if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.Data{"url": hellsingURL}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(h.works.skipped, [][]string{catalog.MergedColumns(taxonomy.MediaWork)}) {
		t.Errorf("skipped = %q", h.works.skipped)
	}
	if len(cat.merges) != 1 {
		t.Fatalf("merges = %d", len(cat.merges))
	}
	m := cat.merges[0]
	if m.mediaID != "work-1" || m.isNew || m.rec.Ref.SourceID != "267" || m.rec.Ref.Kind != taxonomy.MediaWork {
		t.Errorf("merge = %+v", m)
	}
	if m.vals[catalog.FieldTitleRomaji] != "Hellsing" || m.vals[catalog.FieldStatus] == nil || *m.rec.Format != "MANGA" {
		t.Errorf("values = %+v record = %+v", m.vals, m.rec)
	}
	if *m.rec.Status != catalog.StatusEnum(taxonomy.MediaWork, m.vals[catalog.FieldStatus].(string)) {
		t.Errorf("record status %q vs value %q", *m.rec.Status, m.vals[catalog.FieldStatus])
	}
	// The adapted anime's source work goes through the catalog too.
	if len(cat.sets) != 1 || cat.sets[0].mediaID != anime270ID || cat.sets[0].value != "work-1" || cat.sets[0].field != catalog.FieldSourceWork {
		t.Errorf("set fields = %+v", cat.sets)
	}
	if len(h.anime.sourceWork) != 0 {
		t.Errorf("source work written directly: %v", h.anime.sourceWork)
	}
	if !reflect.DeepEqual(h.works.ownLinks, []string{hellsingURL}) {
		t.Errorf("own link recorded through RecordLink (URL-keyed): %q", h.works.ownLinks)
	}
}

func TestMangaPageScraper_MalIDHeldElsewhereIsInfo(t *testing.T) {
	h := newMangaHarness(t, map[string]string{hellsingURL: "manga-267-hellsing.html"})
	h.works.heldBy = "work-old"
	if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.Data{"url": hellsingURL}); err != nil {
		t.Fatal(err)
	}
	if w := h.log.at(logger.LevelWarn); len(w) != 0 {
		t.Errorf("unexpected warnings: %q", w)
	}
	found := false
	for _, m := range h.log.at(logger.LevelInfo) {
		if strings.Contains(m, "held by work work-old") {
			found = true
		}
	}
	if !found {
		t.Error("the mal_id holder is logged")
	}
}

// The manga page records its own URL, which can be another slug form than
// the href an anime page saw: the work is found by MAL id, the first link
// whose work exists.
func TestAnimePageScraper_SourceWorkByMalIDUnderAnotherSlug(t *testing.T) {
	const dead = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	h := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"})
	h.links.byMalID["manga/25"] = []linkrepo.Resolved{{RecordID: dead}, {RecordID: work25ID}}
	h.works.live[work25ID] = true

	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.Data{"url": fmabURL}); err != nil {
		t.Fatal(err)
	}
	if h.anime.sourceWork["anime-1"] != work25ID {
		t.Errorf("source work = %v", h.anime.sourceWork)
	}
	if len(h.links.recorded) != 0 {
		t.Errorf("recorded %+v as unresolved", h.links.recorded)
	}
}

// The exact link names a work since deleted: fall through to the MAL id.
func TestAnimePageScraper_DeletedSourceWorkFallsThrough(t *testing.T) {
	const gone = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	h := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"})
	h.links.resolved["https://myanimelist.net/manga/25/Fullmetal_Alchemist"] = &linkrepo.Resolved{Type: linkrepo.RecordManga, RecordID: gone}
	h.links.byMalID["manga/25"] = []linkrepo.Resolved{{RecordID: gone}, {RecordID: work25ID}}
	h.works.live[work25ID] = true

	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.Data{"url": fmabURL}); err != nil {
		t.Fatal(err)
	}
	if h.anime.sourceWork["anime-1"] != work25ID {
		t.Errorf("source work = %v, want the live work", h.anime.sourceWork)
	}
	if !strings.Contains(h.log.String(), "work "+gone+" no longer exists") {
		t.Errorf("missing skip line:\n%s", h.log.String())
	}
}

func TestMangaPageScraper_RepointedLinkIsInfo(t *testing.T) {
	h := newMangaHarness(t, map[string]string{hellsingURL: "manga-267-hellsing.html"})
	h.works.repointedFrom = "work-old"
	if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.Data{"url": hellsingURL}); err != nil {
		t.Fatal(err)
	}
	if w := h.log.at(logger.LevelWarn); len(w) != 0 {
		t.Errorf("warnings = %q", w)
	}
	if !strings.Contains(strings.Join(h.log.at(logger.LevelInfo), "\n"), "Repointed MyAnimeList link "+hellsingURL+" from work work-old to work work-1") {
		t.Errorf("missing repoint line: %q", h.log.at(logger.LevelInfo))
	}
}

func TestAnimePageScraper_NonUUIDSourceWorkIsSkipped(t *testing.T) {
	h := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"})
	h.links.resolved["https://myanimelist.net/manga/25/Fullmetal_Alchemist"] = &linkrepo.Resolved{Type: linkrepo.RecordManga, RecordID: "legacy-25"}

	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.Data{"url": fmabURL}); err != nil {
		t.Fatal(err)
	}
	if len(h.anime.sourceWork) != 0 {
		t.Errorf("wrote a non-uuid source work: %v", h.anime.sourceWork)
	}
	if w := h.scope.Warnings(); len(w) != 0 {
		t.Errorf("warnings = %q", w)
	}
	if !strings.Contains(h.log.String(), `it names "legacy-25", which is not a row id`) {
		t.Errorf("missing skip line:\n%s", h.log.String())
	}
}

func TestAnimePageScraper_SourceWorkLogFollowsThePlan(t *testing.T) {
	h := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"})
	h.links.resolved["https://myanimelist.net/manga/25/Fullmetal_Alchemist"] = &linkrepo.Resolved{Type: linkrepo.RecordManga, RecordID: work25ID}
	h.works.live[work25ID] = true
	cat := &fakeCatalog{setPlan: &catalog.Plan{}} // AniList's relation already there
	h.deps.Catalog = cat
	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.Data{"url": fmabURL}); err != nil {
		t.Fatal(err)
	}
	logs := h.log.String()
	if strings.Contains(logs, "Linked anime anime-1 to work") {
		t.Errorf("claims a link the merge did not make:\n%s", logs)
	}
	if !strings.Contains(logs, "Anime anime-1 source work unchanged") {
		t.Errorf("missing the unchanged line:\n%s", logs)
	}

	cat.setPlan = &catalog.Plan{Locked: []string{"source_work_id"}}
	h.log.Reset()
	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.Data{"url": fmabURL}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.log.String(), "source work is locked") {
		t.Errorf("missing the locked line:\n%s", h.log.String())
	}
}

func TestAnimePageScraper_LogsThePageTitle(t *testing.T) {
	h := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"})
	h.anime.rowTitle = ptrTo("AniList's title")
	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.Data{"url": fmabURL}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.log.String(), "Queued episode scraping for Fullmetal Alchemist: Brotherhood") {
		t.Errorf("log lines name the scraped title:\n%s", h.log.String())
	}
}

func TestCollectorsRecordLinksByURL(t *testing.T) {
	h := newAPHarness(t, map[string]string{
		"https://myanimelist.net/topanime.php?limit=50":    "topanime-limit-50.html",
		"https://myanimelist.net/anime/season/2025/summer": "season-2025-summer.html",
	})
	if err := NewRankingCollector(h.deps, linkrepo.RecordAnime).Handle(h.ctx, progress.Data{"url": "https://myanimelist.net/topanime.php?limit=50"}); err != nil {
		t.Fatal(err)
	}
	if len(h.links.recorded) == 0 || h.links.byLink != len(h.links.recorded) {
		t.Errorf("ranking: %d recorded, %d by URL", len(h.links.recorded), h.links.byLink)
	}
	n := len(h.links.recorded)
	if err := NewSeasonCollector(h.deps).Handle(h.ctx, progress.Data{"url": "https://myanimelist.net/anime/season/2025/summer", "seasonYear": "SUMMER_2025"}); err != nil {
		t.Fatal(err)
	}
	if len(h.links.recorded) == n || h.links.byLink != len(h.links.recorded) {
		t.Errorf("season: %d recorded, %d by URL", len(h.links.recorded)-n, h.links.byLink-n)
	}
}

// Two workers created a row for one new MAL id; this one lost: its row is
// dropped and the scrape writes to the winner.
func TestAnimePageScraper_LostCreateRaceDropsTheDuplicate(t *testing.T) {
	h := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"})
	cat := &fakeCatalog{foreignOnce: "anime-winner"}
	h.deps.Catalog = cat
	h.anime.result.Created = true
	// The first match also moved a link off the winner; that row is the
	// real one, so the repoint must not be reported against it.
	h.anime.result.RepointedFrom = "anime-winner"
	h.anime.after = &anime.MalUpsert{MatchedBy: "external_id"}

	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.Data{"url": fmabURL}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(h.anime.deleted, []string{"anime-1"}) {
		t.Errorf("deleted = %q, want the duplicate", h.anime.deleted)
	}
	if len(h.anime.upserts) != 2 || len(cat.merges) != 2 || cat.merges[1].mediaID != "anime-winner" || cat.merges[1].isNew {
		t.Errorf("upserts %d, merges %+v", len(h.anime.upserts), cat.merges)
	}
	if len(h.queue.items) == 0 || h.queue.items[0]["id"] != "anime-winner" {
		t.Errorf("follow-ups queued for %v", h.queue.items)
	}
	if w := h.scope.Warnings(); len(w) != 0 {
		t.Errorf("warnings = %q", w)
	}
	if strings.Contains(h.log.String(), "Repointed") {
		t.Errorf("reported the dropped row's repoint:\n%s", h.log.String())
	}
}

// Matched B while external_id names A: nothing is deleted and every write
// after the merge goes to A, which gets MAL's merged columns.
func TestAnimePageScraper_ForeignMatchMovesToTheExternalIDTitle(t *testing.T) {
	h := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"})
	cat := &fakeCatalog{foreignOnce: "anime-winner"}
	h.deps.Catalog = cat
	h.anime.result.MatchedBy = "myanimelist_link"
	h.anime.result.PreviousMalID = ptrTo(9999)
	// Matching again moves the link off the row left behind.
	h.anime.after = &anime.MalUpsert{MatchedBy: "external_id", RepointedFrom: "anime-1"}

	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.Data{"url": fmabURL}); err != nil {
		t.Fatal(err)
	}
	if len(h.anime.deleted) != 0 {
		t.Errorf("deleted a row it did not create: %q", h.anime.deleted)
	}
	if !reflect.DeepEqual(h.anime.restored, []string{"anime-1/5114/9999"}) {
		t.Errorf("restored = %q, want the matched row's own mal_id put back", h.anime.restored)
	}
	if n := strings.Count(h.log.String(), "anime-1 may be a duplicate"); n != 1 {
		t.Errorf("reported the row left behind %d times:\n%s", n, h.log.String())
	}
	if len(cat.merges) != 2 || cat.merges[1].mediaID != "anime-winner" {
		t.Errorf("merges %+v", cat.merges)
	}
	for _, item := range h.queue.items {
		if item["id"] != "anime-winner" {
			t.Errorf("follow-up queued for %v", item)
		}
	}
	if !strings.Contains(h.log.String(), "anime-1 may be a duplicate") {
		t.Errorf("log:\n%s", h.log.String())
	}
	if w := h.scope.Warnings(); len(w) != 0 {
		t.Errorf("warnings = %q", w)
	}

	// Still foreign after matching again: the item fails cleanly, nothing
	// else is written, and the second write is undone too: a matched row
	// gets its mal_id back, a created one is dropped with its link.
	// A revived row (a deleted row's id a link names) is deleted without
	// touching the links.
	for _, c := range []struct{ created, revived bool }{{false, false}, {true, false}, {true, true}} {
		created := c.created
		h2 := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"})
		h2.deps.Catalog = &fakeCatalog{foreignAlways: "elsewhere"}
		h2.anime.result.Created = created
		h2.anime.result.Revived = c.revived
		if !created {
			h2.anime.result.PreviousMalID = ptrTo(9999)
		}
		// The second write moved the link off a live row.
		h2.anime.result.RepointedFrom = "anime-prev"
		if err := NewAnimePageScraper(h2.deps).Handle(h2.ctx, progress.Data{"url": fmabURL}); err == nil {
			t.Fatal("want an error")
		}
		var back []string
		for _, in := range h2.links.recorded {
			if in.Link == fmabURL {
				back = append(back, in.AnimeID)
			}
		}
		if !reflect.DeepEqual(back, []string{"anime-prev"}) || h2.links.byLink != len(h2.links.recorded) {
			t.Errorf("%+v link put back to %q (by URL: %d of %d)", c, back, h2.links.byLink, len(h2.links.recorded))
		}
		if len(h2.queue.items) != 0 || len(h2.anime.upserts) != 2 {
			t.Errorf("created=%v queued %v after %d upserts", created, h2.queue.items, len(h2.anime.upserts))
		}
		wantRestored := []string{"anime-1/5114/9999", "anime-1/5114/9999"}
		var wantDropped, wantDeleted []string
		switch {
		case c.revived:
			wantRestored, wantDeleted = nil, []string{"anime-1", "anime-1"}
		case created:
			wantRestored, wantDropped, wantDeleted = nil, []string{"anime-1"}, []string{"anime-1"}
		}
		if !reflect.DeepEqual(h2.anime.restored, wantRestored) || !reflect.DeepEqual(h2.anime.dropped, wantDropped) || !reflect.DeepEqual(h2.anime.deleted, wantDeleted) {
			t.Errorf("%+v restored %q dropped %q deleted %q", c, h2.anime.restored, h2.anime.dropped, h2.anime.deleted)
		}
	}
}

// The manga page converges the same way, and drops a work it just created.
func TestMangaPageScraper_ForeignMatchMovesToTheExternalIDTitle(t *testing.T) {
	for _, created := range []bool{false, true} {
		h := newMangaHarness(t, map[string]string{hellsingURL: "manga-267-hellsing.html"})
		cat := &fakeCatalog{foreignOnce: "work-winner"}
		h.deps.Catalog = cat
		h.works.created = created
		h.works.afterID = "work-winner"
		if !created {
			// The row left behind is what the link named and what held
			// the mal_id: reported once, by the loop.
			h.works.repointedFrom = "work-1"
			h.works.heldBy = "work-1"
			h.works.previous = ptrTo(9999)
		}

		if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.Data{"url": hellsingURL}); err != nil {
			t.Fatal(err)
		}
		if len(cat.merges) != 2 || cat.merges[1].mediaID != "work-winner" {
			t.Errorf("created=%v merges %+v", created, cat.merges)
		}
		if want := map[bool]int{false: 0, true: 1}[created]; len(h.works.deleted) != want {
			t.Errorf("created=%v deleted %q", created, h.works.deleted)
		}
		if want := map[bool][]string{false: {"work-1/267/9999"}, true: nil}[created]; !reflect.DeepEqual(h.works.restored, want) {
			t.Errorf("created=%v restored %q, want %q", created, h.works.restored, want)
		}
		if !created {
			if n := strings.Count(strings.Join(h.log.at(logger.LevelInfo), "\n"), "work-1 may be a duplicate"); n != 1 {
				t.Errorf("reported the work left behind %d times: %q", n, h.log.at(logger.LevelInfo))
			}
		}
		var own []string
		for _, in := range h.links.recorded {
			if in.Type == linkrepo.RecordManga {
				own = append(own, in.RecordID)
			}
		}
		if !reflect.DeepEqual(own, []string{"work-winner"}) {
			t.Errorf("created=%v own link recorded for %q", created, own)
		}
		if w := h.log.at(logger.LevelWarn); len(w) != 0 {
			t.Errorf("warnings = %q", w)
		}
	}
	// Still foreign after matching again: the second write is undone too.
	for _, created := range []bool{false, true} {
		h := newMangaHarness(t, map[string]string{hellsingURL: "manga-267-hellsing.html"})
		h.deps.Catalog = &fakeCatalog{foreignAlways: "elsewhere"}
		h.works.createdAll = created
		h.works.previous = ptrTo(9999)
		if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.Data{"url": hellsingURL}); err == nil {
			t.Fatal("want an error")
		}
		if len(h.works.ownLinks) != 0 {
			t.Errorf("recorded links after failing: %q", h.works.ownLinks)
		}
		wantRestored := []string{"work-1/267/9999", "work-1/267/9999"}
		var wantDeleted []string
		if created {
			wantRestored, wantDeleted = nil, []string{"work-1", "work-1"}
		}
		if !reflect.DeepEqual(h.works.restored, wantRestored) || !reflect.DeepEqual(h.works.deleted, wantDeleted) {
			t.Errorf("created=%v restored %q deleted %q", created, h.works.restored, h.works.deleted)
		}
	}
}

// The first write found the MAL id held by a third work; the scrape moved
// on, and that holder is still reported.
func TestMangaPageScraper_ForeignMatchKeepsTheFirstHolder(t *testing.T) {
	h := newMangaHarness(t, map[string]string{hellsingURL: "manga-267-hellsing.html"})
	h.deps.Catalog = &fakeCatalog{foreignOnce: "work-winner"}
	h.works.afterID = "work-winner"
	h.works.heldByFirst = "work-other"

	if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.Data{"url": hellsingURL}); err != nil {
		t.Fatal(err)
	}
	info := strings.Join(h.log.at(logger.LevelInfo), "\n")
	if !strings.Contains(info, "held by work work-other; work work-1 (matched by mal_id) was updated without it before the scrape moved to work-winner; work-other may be a duplicate") {
		t.Errorf("first holder not reported:\n%s", info)
	}
	if w := h.log.at(logger.LevelWarn); len(w) != 0 {
		t.Errorf("warnings = %q", w)
	}
}

// Merged strings are trimmed as RecordValues reads MAL's record back, so
// the scrape and a later sync agree on MAL's value.
func TestCatalogValuesMatchTheRecordReadBack(t *testing.T) {
	a := &animerepo.Anime{
		MalID:    ptrTo(5114),
		TitleEn:  ptrTo("  Fullmetal Alchemist: Brotherhood \n"),
		TitleJp:  ptrTo("\t鋼の錬金術師 "),
		Synopsis: ptrTo("\n  A story.  \n"),
		ImageURL: ptrTo(" https://cdn.myanimelist.net/images/anime/1223/96541.jpg\n"),
	}
	rec, vals := animeCatalog(fmabURL, a, nil)
	back, err := catalog.RecordValues(context.Background(), taxonomy.MediaAnime, rec, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []catalog.Field{catalog.FieldTitleEn, catalog.FieldTitleNative, catalog.FieldSynopsis, catalog.FieldImage} {
		if vals[f] != back[f] {
			t.Errorf("%s: scrape %q, record %q", f, vals[f], back[f])
		}
	}
	w := &workrepo.Work{MalID: ptrTo(2), TitleEn: ptrTo(" Berserk "), Synopsis: ptrTo(" Guts. "), ImageURL: ptrTo("\thttps://cdn.myanimelist.net/images/manga/1/157897.jpg ")}
	wrec, wvals := workCatalog("https://myanimelist.net/manga/2/Berserk", w)
	wback, err := catalog.RecordValues(context.Background(), taxonomy.MediaWork, wrec, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []catalog.Field{catalog.FieldTitleEn, catalog.FieldSynopsis, catalog.FieldImage} {
		if wvals[f] != wback[f] {
			t.Errorf("work %s: scrape %q, record %q", f, wvals[f], wback[f])
		}
	}
}

// The manga side resolves adaptations like the anime side: a dead exact
// target falls through to the oldest live link for the MAL id.
func TestMangaPageScraper_AdaptationByLiveMalID(t *testing.T) {
	const dead = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	h := newMangaHarness(t, map[string]string{hellsingURL: "manga-267-hellsing.html"})
	h.links.resolved["https://myanimelist.net/anime/270/Hellsing"] = &linkrepo.Resolved{Type: linkrepo.RecordAnime, RecordID: dead}
	h.links.byMalID = map[string][]linkrepo.Resolved{"anime/270": {{RecordID: dead}, {RecordID: anime270ID}}}
	h.anime.gone = map[string]bool{dead: true}
	h.anime.sources[anime270ID] = "Manga"

	if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.Data{"url": hellsingURL}); err != nil {
		t.Fatal(err)
	}
	if h.anime.sourceWork[anime270ID] != "work-1" {
		t.Errorf("source work = %v", h.anime.sourceWork)
	}
	for _, id := range h.anime.asked {
		if id == dead {
			t.Error("asked a deleted anime for its source")
		}
	}
}

func TestCatalogMappingHelpers(t *testing.T) {
	if id := animeMalID("https://myanimelist.net/anime/5114/Fullmetal"); id == nil || *id != 5114 {
		t.Errorf("animeMalID = %v", id)
	}
	if animeMalID("https://myanimelist.net/manga/1") != nil {
		t.Error("a manga URL is not an anime id")
	}
	if f := animeFormat(ptrTo("Movie")); *f != "MOVIE" {
		t.Errorf("format = %q", *f)
	}
	if animeFormat(ptrTo("Unknown")) != nil {
		t.Error("unknown type has no format")
	}
	if s := statusEnum(taxonomy.MediaWork, ptrTo("On Hiatus")); *s != "HIATUS" {
		t.Errorf("status = %q", *s)
	}
	if statusEnum(taxonomy.MediaAnime, ptrTo("Something")) != nil {
		t.Error("an unknown status has no enum")
	}
	if s := score(ptrTo(" 9.11 ")); *s != 9.11 {
		t.Errorf("score = %v", *s)
	}
	if score(ptrTo("N/A")) != nil {
		t.Error("N/A is no score")
	}
}

func ptrTo[T any](v T) *T { return &v }

// The work left behind cannot have its old mal_id back (another work took
// it meanwhile): it is left with none, at Info, and the scrape carries on.
func TestMangaPageScraper_RestoreFindsThePreviousMalIDHeld(t *testing.T) {
	h := newMangaHarness(t, map[string]string{hellsingURL: "manga-267-hellsing.html"})
	h.deps.Catalog = &fakeCatalog{foreignOnce: "work-winner"}
	h.works.afterID = "work-winner"
	h.works.previous = ptrTo(9999)
	h.works.restoreHeldBy = "work-other"

	if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.Data{"url": hellsingURL}); err != nil {
		t.Fatal(err)
	}
	info := strings.Join(h.log.at(logger.LevelInfo), "\n")
	if !strings.Contains(info, "Work work-1 is left without a mal_id: its previous mal_id 9999 is held by work work-other") {
		t.Errorf("holder not reported:\n%s", info)
	}
	// Left NULL for a holder: the duplicate line says nothing more.
	if strings.Contains(info, "restored)") || strings.Contains(info, "cleared)") {
		t.Errorf("suffix on a work left NULL for a holder:\n%s", info)
	}
	if w := h.log.at(logger.LevelWarn); len(w) != 0 {
		t.Errorf("warnings = %q", w)
	}
}

// What giving a row its mal_id back did, in the duplicate line: restored
// for an earlier id, cleared when it had none.
func TestAnimePageScraper_RestoreSuffix(t *testing.T) {
	for _, c := range []struct {
		prev *int
		want string
	}{{ptrTo(9999), "may be a duplicate (its previous mal_id restored)"}, {nil, "may be a duplicate (its mal_id cleared)"}} {
		h := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"})
		h.deps.Catalog = &fakeCatalog{foreignOnce: "anime-winner"}
		h.anime.result.PreviousMalID = c.prev
		h.anime.after = &anime.MalUpsert{MatchedBy: "external_id"}
		if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.Data{"url": fmabURL}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(h.log.String(), c.want) {
			t.Errorf("prev %s: want %q in\n%s", intOrNil(c.prev), c.want, h.log.String())
		}
	}
	if s := restoreSuffix(false, ptrTo(1)); s != "" {
		t.Errorf("nothing changed, suffix %q", s)
	}
}

// The first write moved the link off a third row; the scrape then moved
// to the external_id's title. That third row is still reported, once.
func TestAnimePageScraper_ForeignMatchKeepsTheFirstRepoint(t *testing.T) {
	h := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"})
	h.deps.Catalog = &fakeCatalog{foreignOnce: "anime-winner"}
	h.anime.result.MatchedBy = "external_id"
	h.anime.result.RepointedFrom = "anime-third"
	h.anime.after = &anime.MalUpsert{MatchedBy: "external_id", RepointedFrom: "anime-1"}
	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.Data{"url": fmabURL}); err != nil {
		t.Fatal(err)
	}
	logs := h.log.String()
	if !strings.Contains(logs, "from anime anime-third to anime anime-1 (matched by external_id) before the scrape moved to anime-winner; anime-third may be a duplicate") {
		t.Errorf("first repoint not reported:\n%s", logs)
	}
	if n := strings.Count(logs, "anime-third may be a duplicate"); n != 1 {
		t.Errorf("reported %d times", n)
	}
	if n := strings.Count(logs, "anime-1 may be a duplicate"); n != 1 {
		t.Errorf("row left behind reported %d times:\n%s", n, logs)
	}
	if w := h.scope.Warnings(); len(w) != 0 {
		t.Errorf("warnings = %q", w)
	}
}
