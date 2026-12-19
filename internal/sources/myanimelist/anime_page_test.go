package myanimelist

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"

	animerepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_season"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	workrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/services/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
	"github.com/weeb-vip/anime-scraper-go/internal/services/work"
)

// The fakes below are prefixed "ap" so they cannot collide with the other
// handlers' test fakes in this package.

// apLoader serves fixtures from parse/testdata by URL.
type apLoader struct {
	t       *testing.T
	pages   map[string]string
	partial bool
	opts    []fetch.Options
}

func (l *apLoader) Load(_ context.Context, url string, opts fetch.Options) (*fetch.Page, error) {
	l.opts = append(l.opts, opts)
	name, ok := l.pages[url]
	if !ok {
		return nil, errors.New("apLoader: no fixture for " + url)
	}
	raw, err := os.ReadFile(filepath.Join("parse", "testdata", name))
	if err != nil {
		l.t.Fatal(err)
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(raw))
	if err != nil {
		l.t.Fatal(err)
	}
	return &fetch.Page{URL: url, Doc: doc, Partial: l.partial}, nil
}

type apUpsert struct {
	in     animerepo.Anime
	malURL string
	name   string
	skip   []string
}

type apSeason struct {
	animeID, season string
	status          anime_season.Status
}

// apAnime is the anime service; methods the handlers do not call panic via
// the nil embedded interface.
type apAnime struct {
	anime.AnimeServiceImpl
	upserts    []apUpsert
	seasons    []apSeason
	sourceWork map[string]string
	seasonErr  error
	// result is what UpsertFromMyAnimeList reports (Anime is filled in).
	result anime.MalUpsert
	// rowTitle is the saved row's title_en, when it is not the page's.
	rowTitle *string
	// dropped is every DeleteCreated call, "<id>-><owner>".
	dropped []string
	// heldBy is the row ClaimMalID says holds the MAL id ("" for none).
	heldBy string
	// fields is every UpdateFields call, by id.
	fields map[string]map[string]any
}

func (a *apAnime) UpsertFromMyAnimeList(_ context.Context, in *animerepo.Anime, malURL, name string, skip []string) (*anime.MalUpsert, error) {
	a.upserts = append(a.upserts, apUpsert{in: *in, malURL: malURL, name: name, skip: skip})
	out := *in
	out.ID = "anime-1"
	if a.rowTitle != nil {
		out.TitleEn = a.rowTitle // the row keeps another source's title
	}
	if slices.Contains(skip, "mal_id") {
		out.MalID = nil // left for the caller to write after the merge
	}
	res := a.result
	res.Anime = &out
	return &res, nil
}

func (a *apAnime) DeleteCreated(_ context.Context, id, owner string) error {
	a.dropped = append(a.dropped, id+"->"+owner)
	return nil
}

func (a *apAnime) UpdateFields(_ context.Context, id string, cols map[string]any) error {
	if a.fields == nil {
		a.fields = map[string]map[string]any{}
	}
	a.fields[id] = cols
	return nil
}

// ClaimMalID records the claim with the UpdateFields calls (as the mal_id
// column it writes); heldBy answers for another row holding the MAL id.
func (a *apAnime) ClaimMalID(ctx context.Context, id string, malID int) (string, error) {
	if a.heldBy != "" {
		return a.heldBy, nil
	}
	return "", a.UpdateFields(ctx, id, map[string]any{"mal_id": malID})
}

func (a *apAnime) SetSourceWork(_ context.Context, animeID, workID string) error {
	if a.sourceWork == nil {
		a.sourceWork = map[string]string{}
	}
	a.sourceWork[animeID] = workID
	return nil
}

func (a *apAnime) AddSeason(_ context.Context, animeID, season string, status anime_season.Status) error {
	a.seasons = append(a.seasons, apSeason{animeID, season, status})
	return a.seasonErr
}

type apLinks struct {
	links.LinkServiceImpl
	mu       sync.Mutex
	recorded []linkrepo.UpsertInput
	byLink   int
	resolved map[string]*linkrepo.Resolved
	// byMalID is MalIDTargets' answer, keyed "<type>/<id>".
	byMalID map[string][]linkrepo.Resolved
	failOn  string
}

func (l *apLinks) Record(_ context.Context, in linkrepo.UpsertInput) (*linkrepo.MyanimelistLink, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recorded = append(l.recorded, in)
	if l.failOn != "" && in.Link == l.failOn {
		return nil, errors.New("duplicate key value violates unique constraint")
	}
	return &linkrepo.MyanimelistLink{Link: in.Link, Name: in.Name, Type: in.Type}, nil
}

// RecordByLink is Record keyed on the URL; byLink says which was used.
func (l *apLinks) RecordByLink(ctx context.Context, in linkrepo.UpsertInput) (*linkrepo.MyanimelistLink, error) {
	l.mu.Lock()
	l.byLink++
	l.mu.Unlock()
	return l.Record(ctx, in)
}

func (l *apLinks) LiveMalIDTarget(ctx context.Context, t linkrepo.RecordType, malID int, alive linkrepo.Alive) (string, error) {
	for _, r := range l.byMalID[fmt.Sprintf("%s/%d", t, malID)] {
		ok, err := alive(ctx, r.RecordID)
		if err != nil || ok {
			return r.RecordID, err
		}
	}
	return "", nil
}

func (l *apLinks) MalIDTargets(_ context.Context, t linkrepo.RecordType, malID int) ([]linkrepo.Resolved, error) {
	return l.byMalID[fmt.Sprintf("%s/%d", t, malID)], nil
}

func (l *apLinks) Resolve(_ context.Context, link string) (*linkrepo.Resolved, error) {
	return l.resolved[link], nil
}

// apWorks is the work service: works that exist, by id.
type apWorks struct {
	work.WorkServiceImpl
	live map[string]bool
}

func (w *apWorks) FindByID(_ context.Context, id string) (*workrepo.Work, error) {
	if !w.live[id] {
		return nil, nil
	}
	return &workrepo.Work{ID: id}, nil
}

type apRecords struct{ urls []string }

func (r *apRecords) RecordSuccess(url string) error {
	r.urls = append(r.urls, url)
	return nil
}
func (r *apRecords) ScrapedURLs() (map[string]bool, error) { return nil, nil }

type apQueue struct{ items []progress.Data }

func (q *apQueue) Queue(_ context.Context, data progress.Data) { q.items = append(q.items, data) }

type apHarness struct {
	deps    *Deps
	loader  *apLoader
	anime   *apAnime
	links   *apLinks
	works   *apWorks
	records *apRecords
	queue   *apQueue
	log     *bytes.Buffer
	scope   *progress.ItemScope
	ctx     context.Context
}

func newAPHarness(t *testing.T, pages map[string]string, dataTypes ...string) *apHarness {
	h := &apHarness{
		loader:  &apLoader{t: t, pages: pages},
		anime:   &apAnime{},
		links:   &apLinks{resolved: map[string]*linkrepo.Resolved{}, byMalID: map[string][]linkrepo.Resolved{}},
		works:   &apWorks{live: map[string]bool{}},
		records: &apRecords{},
		queue:   &apQueue{},
		log:     &bytes.Buffer{},
		scope:   &progress.ItemScope{ID: "anime:5114"},
	}
	h.deps = &Deps{
		Loader:    h.loader,
		Queue:     h.queue,
		Anime:     h.anime,
		Links:     h.links,
		Works:     h.works,
		Records:   h.records,
		Log:       logger.NewWithClock(logger.LevelDebug, h.log, func() time.Time { return time.Unix(0, 0) }),
		DataTypes: NewDataTypes(dataTypes),
	}
	h.ctx = progress.WithScope(context.Background(), h.scope)
	return h
}

const fmabURL = "https://myanimelist.net/anime/5114/Fullmetal_Alchemist__Brotherhood"

func TestAnimePageScraper_SavesQueuesAndRecords(t *testing.T) {
	h := newAPHarness(t, map[string]string{fmabURL + "?q=1": "anime-5114-fmab.html"})
	data := progress.Data{"url": fmabURL + "?q=1", "seasonYear": "SPRING_2009"}

	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, data); err != nil {
		t.Fatal(err)
	}

	if len(h.loader.opts) != 1 || h.loader.opts[0].Render != fetch.RenderUnset {
		t.Errorf("load options = %+v, want the render left to MAL's profile", h.loader.opts)
	}

	if len(h.anime.upserts) != 1 {
		t.Fatalf("upserts = %d, want 1", len(h.anime.upserts))
	}
	up := h.anime.upserts[0]
	if up.malURL != fmabURL || up.name != "Fullmetal Alchemist: Brotherhood" {
		t.Errorf("upsert link/name = %q / %q", up.malURL, up.name)
	}
	a := up.in
	if *a.TitleEn != "Fullmetal Alchemist: Brotherhood" || *a.TitleJp != "鋼の錬金術師 FULLMETAL ALCHEMIST" ||
		*a.Type != "TV" || *a.Episodes != 64 || *a.Ranking != 2 || *a.AnidbID != "6107" ||
		*a.Rating != "9.11" || *a.Source != "Manga" || *a.Status != "Finished Airing" {
		t.Errorf("anime fields wrong: %+v", a)
	}
	if !a.StartDate.Equal(time.Date(2009, 4, 5, 0, 0, 0, 0, time.UTC)) || !a.EndDate.Equal(time.Date(2010, 7, 4, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("dates = %v - %v", a.StartDate, a.EndDate)
	}
	if !reflect.DeepEqual([]string(a.Genres), []string{"Action", "Adventure", "Drama", "Fantasy"}) {
		t.Errorf("genres = %q", a.Genres)
	}
	if a.MalID == nil || *a.MalID != 5114 {
		t.Errorf("mal_id = %v, want 5114 from the URL", a.MalID)
	}
	if up.skip != nil {
		t.Errorf("without a catalog every column is written, skipped %q", up.skip)
	}

	// Source work not scraped yet: kept as an unresolved manga link.
	wantLink := linkrepo.UpsertInput{Name: "Fullmetal Alchemist", Link: "https://myanimelist.net/manga/25/Fullmetal_Alchemist", Type: linkrepo.RecordManga}
	if !reflect.DeepEqual(h.links.recorded, []linkrepo.UpsertInput{wantLink}) {
		t.Errorf("links recorded = %+v, want %+v", h.links.recorded, wantLink)
	}
	if h.links.byLink != 1 {
		t.Errorf("the unresolved link is recorded keyed on its URL only (no name fallback)")
	}

	if !reflect.DeepEqual(h.anime.seasons, []apSeason{{"anime-1", "SPRING_2009", anime_season.StatusUnknown}}) {
		t.Errorf("seasons = %+v", h.anime.seasons)
	}

	wantQueue := []progress.Data{
		{"url": fmabURL + "?q=1", "id": "anime-1", "type": "characters_staff"},
		{"url": fmabURL + "?q=1", "id": "anime-1", "type": "episodes"},
	}
	if !reflect.DeepEqual(h.queue.items, wantQueue) {
		t.Errorf("queued = %+v, want %+v", h.queue.items, wantQueue)
	}

	if !reflect.DeepEqual(h.records.urls, []string{fmabURL + "?q=1"}) {
		t.Errorf("records = %q", h.records.urls)
	}
	if h.scope.Label() != "Fullmetal Alchemist: Brotherhood" {
		t.Errorf("label = %q", h.scope.Label())
	}
	if w := h.scope.Warnings(); len(w) != 0 {
		t.Errorf("unexpected warnings (item would be partial): %q", w)
	}
	logs := h.log.String()
	for _, want := range []string{
		"INFO [ScraperCommandModule] [item:anime:5114] Queued episode scraping for Fullmetal Alchemist: Brotherhood",
		"INFO [ScraperCommandModule] [item:anime:5114] Recording successful scrape: " + fmabURL + "?q=1",
		"DEBUG [ScraperCommandModule] [item:anime:5114] rankContent: #2",
		"DEBUG [ScraperCommandModule] [item:anime:5114] Added season SPRING_2009 for anime: Fullmetal Alchemist: Brotherhood",
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("log lacks %q:\n%s", want, logs)
		}
	}
}

func TestAnimePageScraper_ResolvedSourceAndMainOnly(t *testing.T) {
	h := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"}, DataMain)
	h.links.resolved["https://myanimelist.net/manga/25/Fullmetal_Alchemist"] = &linkrepo.Resolved{Type: linkrepo.RecordManga, RecordID: work25ID}
	h.works.live[work25ID] = true
	h.loader.partial = true

	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.Data{"url": fmabURL}); err != nil {
		t.Fatal(err)
	}
	if h.anime.sourceWork["anime-1"] != work25ID {
		t.Errorf("source work = %v", h.anime.sourceWork)
	}
	if len(h.links.recorded) != 0 {
		t.Errorf("recorded links = %+v, want none", h.links.recorded)
	}
	if len(h.anime.seasons) != 0 {
		t.Errorf("seasons = %+v, want none without seasonYear", h.anime.seasons)
	}
	if len(h.queue.items) != 0 {
		t.Errorf("queued = %+v, want nothing with --data main", h.queue.items)
	}
	// A partial load is a warning, so the item shows as partial.
	if w := h.scope.Warnings(); len(w) != 1 || !strings.Contains(w[0], "Continuing with partial page load for anime") {
		t.Errorf("warnings = %q", w)
	}
	if !strings.Contains(h.log.String(), "Skipping episode scraping for Fullmetal Alchemist: Brotherhood (not in --data)") {
		t.Errorf("log:\n%s", h.log.String())
	}
}

func TestAnimePageScraper_SeasonErrorIsLoggedNotFatal(t *testing.T) {
	h := newAPHarness(t, map[string]string{fmabURL: "anime-5114-fmab.html"})
	h.anime.seasonErr = errors.New("boom")
	if err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.Data{"url": fmabURL, "seasonYear": "SPRING_2009"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.log.String(), "ERROR [ScraperCommandModule] [item:anime:5114] Error adding season SPRING_2009 for Fullmetal Alchemist: Brotherhood: boom") {
		t.Errorf("log:\n%s", h.log.String())
	}
	if len(h.records.urls) != 1 {
		t.Errorf("records = %q", h.records.urls)
	}
}

func TestAnimePageScraper_NoTitleFails(t *testing.T) {
	// The ranking page has neither title row nor title header.
	h := newAPHarness(t, map[string]string{fmabURL: "topanime-limit-50.html"})
	err := NewAnimePageScraper(h.deps).Handle(h.ctx, progress.Data{"url": fmabURL})
	if err == nil || !strings.Contains(err.Error(), "No english or japanese title") {
		t.Fatalf("err = %v", err)
	}
	if len(h.anime.upserts) != 0 || len(h.records.urls) != 0 {
		t.Errorf("nothing should be saved: %+v %q", h.anime.upserts, h.records.urls)
	}
}

func TestRankingCollector_RecordsLinks(t *testing.T) {
	const url = "https://myanimelist.net/topmanga.php?limit=50"
	h := newAPHarness(t, map[string]string{url: "topanime-limit-50.html"})
	if err := NewRankingCollector(h.deps, linkrepo.RecordManga).Handle(h.ctx, progress.URLData(url)); err != nil {
		t.Fatal(err)
	}
	if h.loader.opts[0].Render != fetch.RenderUnset {
		t.Errorf("ranking pages leave the render to MAL's profile, got %v", h.loader.opts[0].Render)
	}
	if len(h.links.recorded) != 50 {
		t.Fatalf("recorded %d, want 50", len(h.links.recorded))
	}
	want := linkrepo.UpsertInput{Name: "Cowboy Bebop", Link: "https://myanimelist.net/anime/1/Cowboy_Bebop", Type: linkrepo.RecordManga}
	if h.links.recorded[0] != want {
		t.Errorf("first = %+v, want %+v", h.links.recorded[0], want)
	}
	if len(h.queue.items) != 0 {
		t.Errorf("a ranking page queues nothing, got %+v", h.queue.items)
	}
}

func TestRankingCollector_WriteErrorFailsPageAfterTryingAll(t *testing.T) {
	const url = "https://myanimelist.net/topanime.php?limit=50"
	h := newAPHarness(t, map[string]string{url: "topanime-limit-50.html"})
	h.links.failOn = "https://myanimelist.net/anime/1/Cowboy_Bebop"
	err := NewRankingCollector(h.deps, linkrepo.RecordAnime).Handle(h.ctx, progress.URLData(url))
	if err == nil {
		t.Fatal("want the write error")
	}
	if len(h.links.recorded) != 50 {
		t.Errorf("recorded %d, want all 50 attempted", len(h.links.recorded))
	}
}

func TestNewlyAddedCollector_RecordsLinks(t *testing.T) {
	url := NewlyAddedURLs()[0]
	h := newAPHarness(t, map[string]string{url: "anime-newly-added.html"})
	if err := NewNewlyAddedCollector(h.deps).Handle(h.ctx, progress.URLData(url)); err != nil {
		t.Fatal(err)
	}
	if len(h.links.recorded) != 50 {
		t.Fatalf("recorded %d, want 50", len(h.links.recorded))
	}
	first := h.links.recorded[0]
	if first.Link != "https://myanimelist.net/anime/65730/Vibe-ID__Madog" || first.Type != linkrepo.RecordAnime ||
		strings.TrimSpace(first.Name) != "Vibe-ID: Madog" {
		t.Errorf("first = %+v", first)
	}
}

func TestSeasonCollector_RecordsAndQueues(t *testing.T) {
	const url = "https://myanimelist.net/anime/season/2025/summer"
	h := newAPHarness(t, map[string]string{url: "season-2025-summer.html"})
	if err := NewSeasonCollector(h.deps).Handle(h.ctx, progress.Data{"url": url, "seasonYear": "SUMMER_2025"}); err != nil {
		t.Fatal(err)
	}
	if len(h.links.recorded) != 6 {
		t.Fatalf("recorded %d, want 6", len(h.links.recorded))
	}
	wantFirst := linkrepo.UpsertInput{Name: "Dandadan 2nd Season", Link: "https://myanimelist.net/anime/60543/Dandadan_2nd_Season", Type: linkrepo.RecordAnime}
	if h.links.recorded[0] != wantFirst {
		t.Errorf("first link = %+v", h.links.recorded[0])
	}
	if len(h.queue.items) != 6 {
		t.Fatalf("queued %d, want 6", len(h.queue.items))
	}
	wantItem := progress.Data{"url": "https://myanimelist.net/anime/60543/Dandadan_2nd_Season", "seasonYear": "SUMMER_2025", "title": "Dandadan 2nd Season"}
	if !reflect.DeepEqual(h.queue.items[0], wantItem) {
		t.Errorf("first queued = %+v, want %+v", h.queue.items[0], wantItem)
	}
	if !strings.Contains(h.log.String(), "INFO [ScraperCommandModule] [item:anime:5114] Collected 6 seasonal anime for SUMMER_2025") {
		t.Errorf("log:\n%s", h.log.String())
	}
}
