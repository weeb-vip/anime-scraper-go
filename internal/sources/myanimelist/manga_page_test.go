package myanimelist

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"

	animerepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	workrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/services/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
	"github.com/weeb-vip/anime-scraper-go/internal/services/work"
)

// Fakes for the manga handlers. Each embeds its interface, so a call the test
// did not expect panics rather than passing silently.

type mangaFakeLoader struct {
	pages map[string]*fetch.Page
	err   error
	urls  []string
}

func (l *mangaFakeLoader) Load(_ context.Context, url string, opts fetch.Options) (*fetch.Page, error) {
	l.urls = append(l.urls, url)
	if !opts.BlockScripts {
		return nil, errors.New("handler did not block scripts")
	}
	if l.err != nil {
		return nil, l.err
	}
	if p, ok := l.pages[url]; ok {
		return p, nil
	}
	return nil, fmt.Errorf("unexpected load of %s", url)
}

type mangaFakeQueue struct{ items []progress.Data }

func (q *mangaFakeQueue) Queue(_ context.Context, d progress.Data) { q.items = append(q.items, d) }

type mangaLogLine struct {
	level   logger.Level
	message string
}

type mangaFakeLog struct {
	mu    *sync.Mutex
	lines *[]mangaLogLine
}

func newMangaFakeLog() mangaFakeLog {
	return mangaFakeLog{mu: &sync.Mutex{}, lines: &[]mangaLogLine{}}
}

func (l mangaFakeLog) add(level logger.Level, format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	*l.lines = append(*l.lines, mangaLogLine{level, fmt.Sprintf(format, args...)})
}
func (l mangaFakeLog) Debug(_ context.Context, f string, a ...any) { l.add(logger.LevelDebug, f, a...) }
func (l mangaFakeLog) Info(_ context.Context, f string, a ...any)  { l.add(logger.LevelInfo, f, a...) }
func (l mangaFakeLog) Warn(_ context.Context, f string, a ...any)  { l.add(logger.LevelWarn, f, a...) }
func (l mangaFakeLog) Error(_ context.Context, f string, a ...any) { l.add(logger.LevelError, f, a...) }
func (l mangaFakeLog) Item(level logger.Level, _ string, m string) { l.add(level, "%s", m) }
func (l mangaFakeLog) Named(string) logger.Logger                  { return l }

func (l mangaFakeLog) at(level logger.Level) []string {
	var out []string
	for _, line := range *l.lines {
		if line.level == level {
			out = append(out, line.message)
		}
	}
	return out
}

type mangaFakeWorks struct {
	work.WorkServiceImpl
	upserted []*workrepo.Work
	skipped  [][]string
	links    *mangaFakeLinks
	ownLinks []string
	heldBy   string
	// repointedFrom is what RecordLink reports.
	repointedFrom string
	linked        [][4]string
	linkErr       error
	// created marks the first upsert as a new row; afterID is the id later
	// upserts return.
	created bool
	afterID string
	deleted []string
	// createdAll marks every upsert as a new row.
	createdAll bool
	// heldByFirst is the first upsert's MalIDHeldBy (heldBy is every one's).
	heldByFirst string
	// previous is the PreviousMalID every matched upsert reports.
	previous *int
	// restored is every RestoreMalID call, "<id>/<malID>/<prev or nil>".
	restored []string
	// restoreHeldBy is the work RestoreMalID says holds prev by now.
	restoreHeldBy string
}

func (w *mangaFakeWorks) RestoreMalID(_ context.Context, id string, malID int, prev *int) (workrepo.MalIDRestore, error) {
	w.restored = append(w.restored, fmt.Sprintf("%s/%d/%s", id, malID, intOrNil(prev)))
	r := workrepo.MalIDRestore{Changed: true}
	if w.restoreHeldBy != "" {
		r.HeldBy = w.restoreHeldBy
		r.Reason = fmt.Sprintf("its previous mal_id %d is held by work %s", *prev, w.restoreHeldBy)
	}
	return r, nil
}

func (w *mangaFakeWorks) Delete(_ context.Context, id string) error {
	w.deleted = append(w.deleted, id)
	return nil
}

func (w *mangaFakeWorks) Upsert(_ context.Context, in *workrepo.Work) (*workrepo.Work, error) {
	w.upserted = append(w.upserted, in)
	out := *in
	out.ID = "work-1"
	return &out, nil
}

func (w *mangaFakeWorks) UpsertFromMyAnimeList(ctx context.Context, in *workrepo.Work, malURL string, skip []string) (*work.WorkUpsert, error) {
	w.skipped = append(w.skipped, skip)
	saved, err := w.Upsert(ctx, in)
	if err != nil {
		return nil, err
	}
	res := &work.WorkUpsert{Work: saved, MatchedBy: work.MatchedByMalID, MalIDHeldBy: w.heldBy, Created: w.createdAll || w.created && len(w.skipped) == 1}
	if w.heldByFirst != "" && len(w.skipped) == 1 {
		res.MalIDHeldBy = w.heldByFirst
	}
	if !res.Created {
		res.PreviousMalID = w.previous
	}
	if w.afterID != "" && len(w.skipped) > 1 {
		saved.ID, res.MatchedBy = w.afterID, work.MatchedByExternalID
	}
	return res, nil
}

// RecordLink is the work's own MAL link, recorded through links so the
// tests see every link in one place.
func (w *mangaFakeWorks) RecordLink(ctx context.Context, name, malURL, workID string) (string, error) {
	w.ownLinks = append(w.ownLinks, malURL)
	_, err := w.links.Record(ctx, linkrepo.UpsertInput{Name: name, Link: malURL, Type: linkrepo.RecordManga, RecordID: workID})
	return w.repointedFrom, err
}

func (w *mangaFakeWorks) LinkCharacter(_ context.Context, workID, characterID, characterName, role string) error {
	if w.linkErr != nil {
		return w.linkErr
	}
	w.linked = append(w.linked, [4]string{workID, characterID, characterName, role})
	return nil
}

type mangaFakeLinks struct {
	links.LinkServiceImpl
	recorded   []linkrepo.UpsertInput
	byLink     int
	recordErr  func(linkrepo.UpsertInput) error
	resolved   map[string]*linkrepo.Resolved
	byMalID    map[string][]linkrepo.Resolved
	resolveErr error
}

func (l *mangaFakeLinks) Record(_ context.Context, in linkrepo.UpsertInput) (*linkrepo.MyanimelistLink, error) {
	if l.recordErr != nil {
		if err := l.recordErr(in); err != nil {
			return nil, err
		}
	}
	l.recorded = append(l.recorded, in)
	return &linkrepo.MyanimelistLink{Type: in.Type, Name: in.Name, Link: in.Link}, nil
}

// RecordByLink is Record keyed on the URL; byLink counts the calls.
func (l *mangaFakeLinks) RecordByLink(ctx context.Context, in linkrepo.UpsertInput) (*linkrepo.MyanimelistLink, error) {
	l.byLink++
	return l.Record(ctx, in)
}

func (l *mangaFakeLinks) LiveMalIDTarget(ctx context.Context, t linkrepo.RecordType, malID int, alive linkrepo.Alive) (string, error) {
	for _, r := range l.byMalID[fmt.Sprintf("%s/%d", t, malID)] {
		ok, err := alive(ctx, r.RecordID)
		if err != nil || ok {
			return r.RecordID, err
		}
	}
	return "", nil
}

func (l *mangaFakeLinks) Resolve(_ context.Context, link string) (*linkrepo.Resolved, error) {
	if l.resolveErr != nil {
		return nil, l.resolveErr
	}
	return l.resolved[link], nil
}

type mangaUpsertCall struct {
	malID              int
	identity, onInsert anime_character.AnimeCharacter
}

type mangaFakeAnime struct {
	anime.AnimeServiceImpl
	sources    map[string]string
	asked      []string
	gone       map[string]bool
	sourceWork map[string]string
	// existing is rows an anime already created, by MAL id.
	existing map[int]*anime_character.AnimeCharacter
	failFor  int
	upserts  []mangaUpsertCall
}

// FindByID: every anime exists except the gone ones.
func (a *mangaFakeAnime) FindByID(_ context.Context, id string) (*animerepo.Anime, error) {
	if a.gone[id] {
		return nil, nil
	}
	return &animerepo.Anime{ID: id}, nil
}

func (a *mangaFakeAnime) Source(_ context.Context, animeID string) (string, error) {
	a.asked = append(a.asked, animeID)
	return a.sources[animeID], nil
}

func (a *mangaFakeAnime) SetSourceWork(_ context.Context, animeID, workID string) error {
	if a.sourceWork == nil {
		a.sourceWork = map[string]string{}
	}
	a.sourceWork[animeID] = workID
	return nil
}

func (a *mangaFakeAnime) UpsertCharacterByMalID(_ context.Context, malID int, identity, onInsert *anime_character.AnimeCharacter) (*anime_character.AnimeCharacter, error) {
	a.upserts = append(a.upserts, mangaUpsertCall{malID, *identity, *onInsert})
	if malID == a.failFor {
		return nil, errors.New("db down")
	}
	if c, ok := a.existing[malID]; ok {
		return c, nil
	}
	return &anime_character.AnimeCharacter{ID: fmt.Sprintf("new-%d", malID), Name: identity.Name, Image: identity.Image}, nil
}

type mangaFakeRecords struct{ urls []string }

func (r *mangaFakeRecords) RecordSuccess(url string) error {
	r.urls = append(r.urls, url)
	return nil
}
func (r *mangaFakeRecords) ScrapedURLs() (map[string]bool, error) { return nil, nil }

type mangaHarness struct {
	deps    *Deps
	loader  *mangaFakeLoader
	queue   *mangaFakeQueue
	log     mangaFakeLog
	works   *mangaFakeWorks
	links   *mangaFakeLinks
	anime   *mangaFakeAnime
	records *mangaFakeRecords
}

func newMangaHarness(t *testing.T, pages map[string]string) *mangaHarness {
	t.Helper()
	h := &mangaHarness{
		loader:  &mangaFakeLoader{pages: map[string]*fetch.Page{}},
		queue:   &mangaFakeQueue{},
		log:     newMangaFakeLog(),
		works:   &mangaFakeWorks{},
		links:   &mangaFakeLinks{resolved: map[string]*linkrepo.Resolved{}},
		anime:   &mangaFakeAnime{sources: map[string]string{}},
		records: &mangaFakeRecords{},
	}
	h.works.links = h.links
	for url, fixture := range pages {
		h.loader.pages[url] = &fetch.Page{URL: url, Doc: mangaTestDoc(t, fixture)}
	}
	h.deps = &Deps{
		Loader:    h.loader,
		Queue:     h.queue,
		Anime:     h.anime,
		Works:     h.works,
		Links:     h.links,
		Records:   h.records,
		Log:       h.log,
		DataTypes: NewDataTypes(nil),
	}
	return h
}

// mangaTestDoc is a testdata file from the parse package, or inline markup.
func mangaTestDoc(t *testing.T, fixture string) *goquery.Document {
	t.Helper()
	markup := fixture
	if strings.HasSuffix(fixture, ".html") && !strings.Contains(fixture, "<") {
		b, err := os.ReadFile(filepath.Join("parse", "testdata", fixture))
		if err != nil {
			t.Fatal(err)
		}
		markup = string(b)
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(markup))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

const hellsingURL = "https://myanimelist.net/manga/267/Hellsing"

func TestMangaPageScraper_SavesWorkLinksAndFollowUps(t *testing.T) {
	h := newMangaHarness(t, map[string]string{hellsingURL + "?q=1": "manga-267-hellsing.html"})
	h.links.resolved["https://myanimelist.net/anime/270/Hellsing"] = &linkrepo.Resolved{Type: linkrepo.RecordAnime, RecordID: anime270ID}
	// Hellsing Ultimate is not in the catalogue yet: nothing to link.
	h.anime.sources[anime270ID] = "Manga"

	err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.Data{"url": hellsingURL + "?q=1"})
	if err != nil {
		t.Fatal(err)
	}

	if len(h.works.upserted) != 1 {
		t.Fatalf("upserted %d works", len(h.works.upserted))
	}
	w := h.works.upserted[0]
	str := func(p *string) string {
		if p == nil {
			return "<nil>"
		}
		return *p
	}
	num := func(p *int) string {
		if p == nil {
			return "<nil>"
		}
		return fmt.Sprint(*p)
	}
	day := func(p *time.Time) string {
		if p == nil {
			return "<nil>"
		}
		return p.Format(time.RFC3339)
	}
	got := map[string]string{
		"mal_id":         num(w.MalID),
		"type":           string(*w.Type),
		"title_en":       str(w.TitleEn),
		"title_romaji":   str(w.TitleRomaji),
		"title_jp":       str(w.TitleJp),
		"title_synonyms": strings.Join(w.TitleSynonyms, "|"),
		"image_url":      str(w.ImageURL),
		"status":         str(w.Status),
		"volumes":        num(w.Volumes),
		"chapters":       num(w.Chapters),
		"published_from": day(w.PublishedFrom),
		"published_to":   day(w.PublishedTo),
		"demographic":    str(w.Demographic),
		"serialization":  str(w.Serialization),
		"authors":        strings.Join(w.Authors, "|"),
		"score":          fmt.Sprint(*w.Score),
		"ranking":        num(w.Ranking),
		"members":        num(w.Members),
		"favorites":      num(w.Favorites),
	}
	want := map[string]string{
		"mal_id":         "267",
		"type":           "MANGA",
		"title_en":       "Hellsing",
		"title_romaji":   "Hellsing",
		"title_jp":       "ヘルシング",
		"title_synonyms": "Hellsing Cross Fire|Crossfire",
		// .leftside img is lazyloaded (data-src only), so og:image.
		"image_url":      "https://cdn.myanimelist.net/images/manga/3/267321.jpg",
		"status":         "Finished",
		"volumes":        "10",
		"chapters":       "92",
		"published_from": "1997-04-30T00:00:00Z",
		"published_to":   "2008-09-30T00:00:00Z",
		"demographic":    "Seinen",
		"serialization":  "Young King OURs",
		"authors":        "Hirano, Kouta",
		"score":          "8.29",
		"ranking":        "377",
		"members":        "109830",
		"favorites":      "6124",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if w.Synopsis == nil || !strings.HasPrefix(*w.Synopsis, "For centuries, many secret organizations") {
		t.Errorf("synopsis = %v", w.Synopsis)
	}

	wantLinks := []linkrepo.UpsertInput{
		{Type: linkrepo.RecordManga, Name: "Hellsing", Link: hellsingURL, RecordID: "work-1"},
		{Type: linkrepo.RecordStaff, Name: "Hirano, Kouta", Link: "https://myanimelist.net/people/2251/Kouta_Hirano"},
	}
	if !reflect.DeepEqual(h.links.recorded, wantLinks) {
		t.Errorf("recorded links = %+v\nwant %+v", h.links.recorded, wantLinks)
	}

	if want := map[string]string{anime270ID: "work-1"}; !reflect.DeepEqual(h.anime.sourceWork, want) {
		t.Errorf("source work = %v, want %v", h.anime.sourceWork, want)
	}

	wantQueued := []progress.Data{{"url": hellsingURL, "id": "work-1", "type": "manga_characters"}}
	if !reflect.DeepEqual(h.queue.items, wantQueued) {
		t.Errorf("queued = %v, want %v", h.queue.items, wantQueued)
	}
	if !reflect.DeepEqual(h.records.urls, []string{hellsingURL}) {
		t.Errorf("recorded scrapes = %v", h.records.urls)
	}
	if warns := h.log.at(logger.LevelWarn); len(warns) != 0 {
		t.Errorf("warnings: %q", warns)
	}
	infos := h.log.at(logger.LevelInfo)
	wantInfos := []string{"Recording successful scrape: " + hellsingURL, "Scraped manga Hellsing (work-1)"}
	if !reflect.DeepEqual(infos, wantInfos) {
		t.Errorf("info lines = %q, want %q", infos, wantInfos)
	}
}

func TestMangaPageScraper_Berserk(t *testing.T) {
	const url = "https://myanimelist.net/manga/2/Berserk"
	h := newMangaHarness(t, map[string]string{url: "manga-2-berserk.html"})
	h.deps.DataTypes = NewDataTypes([]string{DataMain})

	if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.URLData(url)); err != nil {
		t.Fatal(err)
	}
	w := h.works.upserted[0]
	if w.Volumes != nil || w.Chapters != nil {
		t.Errorf("Unknown volumes/chapters should be nil: %v %v", w.Volumes, w.Chapters)
	}
	if w.PublishedFrom == nil || w.PublishedFrom.Format("2006-01-02") != "1989-08-25" || w.PublishedTo != nil {
		t.Errorf("published = %v to %v", w.PublishedFrom, w.PublishedTo)
	}
	if got := []string(w.Authors); !reflect.DeepEqual(got, []string{"Miura, Kentarou", "Studio Gaga"}) {
		t.Errorf("authors = %q", got)
	}
	var staff []string
	for _, l := range h.links.recorded {
		if l.Type == linkrepo.RecordStaff {
			staff = append(staff, l.Name+" "+l.Link)
		}
	}
	wantStaff := []string{
		"Miura, Kentarou https://myanimelist.net/people/1868/Kentarou_Miura",
		"Studio Gaga https://myanimelist.net/people/49592/Studio_Gaga",
	}
	if !reflect.DeepEqual(staff, wantStaff) {
		t.Errorf("staff links = %q", staff)
	}
	// --data main: no character crawl.
	if len(h.queue.items) != 0 {
		t.Errorf("queued %v without characters in --data", h.queue.items)
	}
}

func TestMangaPageScraper_SkipsAnimeWhoseSourceDisagrees(t *testing.T) {
	h := newMangaHarness(t, map[string]string{hellsingURL: "manga-267-hellsing.html"})
	h.links.resolved["https://myanimelist.net/anime/270/Hellsing"] = &linkrepo.Resolved{Type: linkrepo.RecordAnime, RecordID: anime270ID}
	h.links.resolved["https://myanimelist.net/anime/777/Hellsing_Ultimate"] = &linkrepo.Resolved{Type: linkrepo.RecordAnime, RecordID: "77777777-0777-4777-8777-777777777777"}
	h.anime.sources[anime270ID] = "Light novel"

	if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.URLData(hellsingURL)); err != nil {
		t.Fatal(err)
	}
	if len(h.anime.sourceWork) != 0 {
		t.Errorf("linked %v despite the source mismatch", h.anime.sourceWork)
	}
	debug := strings.Join(h.log.at(logger.LevelDebug), "\n")
	for _, want := range []string{
		"Skipping https://myanimelist.net/anime/270/Hellsing: source Light novel does not match work type Manga",
		"Skipping https://myanimelist.net/anime/777/Hellsing_Ultimate: source unknown does not match work type Manga",
	} {
		if !strings.Contains(debug, want) {
			t.Errorf("missing debug line %q", want)
		}
	}
}

func TestMangaPageScraper_SkipsLegacyNonUUIDAnimeIDs(t *testing.T) {
	const anime777 = "77777777-0777-4777-8777-777777777777"
	h := newMangaHarness(t, map[string]string{hellsingURL: "manga-267-hellsing.html"})
	// A legacy anime_id that is not a uuid: skipped, and the next
	// adaptation is still linked.
	h.links.resolved["https://myanimelist.net/anime/270/Hellsing"] = &linkrepo.Resolved{Type: linkrepo.RecordAnime, RecordID: "4711"}
	h.links.resolved["https://myanimelist.net/anime/777/Hellsing_Ultimate"] = &linkrepo.Resolved{Type: linkrepo.RecordAnime, RecordID: anime777}
	h.anime.sources[anime777] = "Manga"

	if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.URLData(hellsingURL)); err != nil {
		t.Fatal(err)
	}
	if w := h.log.at(logger.LevelWarn); len(w) != 0 {
		t.Errorf("warnings = %q", w)
	}
	if want := map[string]string{anime777: "work-1"}; !reflect.DeepEqual(h.anime.sourceWork, want) {
		t.Errorf("source work = %v, want %v", h.anime.sourceWork, want)
	}
	for _, id := range h.anime.asked {
		if id == "4711" {
			t.Error("looked up a non-uuid id")
		}
	}
	if !strings.Contains(strings.Join(h.log.at(logger.LevelDebug), "\n"), `Skipping https://myanimelist.net/anime/270/Hellsing: it names "4711", which is not a row id`) {
		t.Error("missing the skip line")
	}
	if h.links.byLink == 0 {
		t.Error("author links are recorded by URL")
	}
}

func TestMangaPageScraper_SideEffectFailuresWarnAndCarryOn(t *testing.T) {
	h := newMangaHarness(t, map[string]string{hellsingURL: "manga-267-hellsing.html"})
	h.links.recordErr = func(in linkrepo.UpsertInput) error {
		if in.Type == linkrepo.RecordStaff {
			return errors.New("duplicate key")
		}
		return nil
	}
	h.links.resolveErr = errors.New("connection refused")

	if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.URLData(hellsingURL)); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Could not record author link https://myanimelist.net/people/2251/Kouta_Hirano for work work-1: duplicate key",
		"Could not link adapted anime for work work-1: connection refused",
	}
	if got := h.log.at(logger.LevelWarn); !reflect.DeepEqual(got, want) {
		t.Errorf("warnings = %q, want %q", got, want)
	}
	if len(h.records.urls) != 1 {
		t.Errorf("scrape not recorded")
	}
}

func TestMangaPageScraper_Failures(t *testing.T) {
	t.Run("a page with no title fails so it is retried", func(t *testing.T) {
		h := newMangaHarness(t, map[string]string{hellsingURL: `<html><body><div id="content"></div></body></html>`})
		err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.URLData(hellsingURL))
		if err == nil || err.Error() != "No title of any kind, should retry" {
			t.Errorf("err = %v", err)
		}
		if len(h.works.upserted) != 0 || len(h.records.urls) != 0 {
			t.Errorf("wrote something for an empty page")
		}
	})

	t.Run("og:title stands in for a missing heading", func(t *testing.T) {
		h := newMangaHarness(t, map[string]string{hellsingURL: `<html><head><meta property="og:title" content=" Hellsing "></head><body></body></html>`})
		if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.URLData(hellsingURL)); err != nil {
			t.Fatal(err)
		}
		w := h.works.upserted[0]
		if *w.TitleRomaji != "Hellsing" || *w.TitleEn != "Hellsing" || w.TitleJp != nil || w.Synopsis != nil || w.Score != nil {
			t.Errorf("work = %+v", w)
		}
	})

	t.Run("a load error fails the item", func(t *testing.T) {
		h := newMangaHarness(t, nil)
		h.loader.err = ErrRestricted
		err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.URLData(hellsingURL))
		if !errors.Is(err, ErrRestricted) {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("a partial page warns and carries on", func(t *testing.T) {
		h := newMangaHarness(t, map[string]string{hellsingURL: "manga-267-hellsing.html"})
		h.loader.pages[hellsingURL].Partial = true
		if err := NewMangaPageScraper(h.deps).Handle(context.Background(), progress.URLData(hellsingURL)); err != nil {
			t.Fatal(err)
		}
		want := []string{"Continuing with partial page load for manga: " + hellsingURL}
		if got := h.log.at(logger.LevelWarn); !reflect.DeepEqual(got, want) {
			t.Errorf("warnings = %q", got)
		}
	})
}
