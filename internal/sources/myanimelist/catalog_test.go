package myanimelist

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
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
}

func (c *fakeCatalog) MergedColumns(kind taxonomy.MediaKind) []string {
	return catalog.MergedColumns(kind)
}

func (c *fakeCatalog) Merge(_ context.Context, mediaID string, rec *catalog.Record, vals catalog.Values, isNew bool) (*catalog.Plan, error) {
	c.merges = append(c.merges, fakeMergeCall{mediaID, rec, vals, isNew})
	return &catalog.Plan{}, c.mergeErr
}

func (c *fakeCatalog) SetField(_ context.Context, kind taxonomy.MediaKind, mediaID, source string, f catalog.Field, v any) (*catalog.Plan, error) {
	c.sets = append(c.sets, fakeSetField{kind, mediaID, source, f, v})
	return &catalog.Plan{}, nil
}

func TestAnimePageScraper_MergesThroughTheCatalog(t *testing.T) {
	h := newAPHarness(t, map[string]string{fmabURL + "?q=1": "anime-5114-fmab.html"})
	cat := &fakeCatalog{}
	h.deps.Catalog = cat
	h.anime.result.Created = true
	h.links.resolved["https://myanimelist.net/manga/25/Fullmetal_Alchemist"] = &linkrepo.Resolved{Type: linkrepo.RecordManga, RecordID: "work-25"}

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
	wantSet := []fakeSetField{{taxonomy.MediaAnime, "anime-1", taxonomy.SourceMyAnimeList, catalog.FieldSourceWork, "work-25"}}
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
	h.links.resolved["https://myanimelist.net/anime/270/Hellsing"] = &linkrepo.Resolved{Type: linkrepo.RecordAnime, RecordID: "anime-270"}
	h.anime.sources["anime-270"] = "Manga"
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
	if len(cat.sets) != 1 || cat.sets[0].mediaID != "anime-270" || cat.sets[0].value != "work-1" || cat.sets[0].field != catalog.FieldSourceWork {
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
