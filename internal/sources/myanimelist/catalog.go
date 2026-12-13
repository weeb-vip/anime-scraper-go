package myanimelist

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	animerepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	workrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist/parse"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// What a MAL page gives the multi-source catalog. Two shapes of the same
// scrape:
//
//   - catalog.Values: exactly what the scrape would have written to each
//     merged column (MAL's own words and duration text), so a column MAL
//     wins is written as it always was;
//   - catalog.Record: kept in source_record, so MAL goes stale like any
//     source and another source's merge still sees MAL's values for columns
//     MAL does not own. Its duration is left out: MAL's text ("1 hr. per
//     ep.") does not survive a round trip through minutes, and a merge falls
//     back to the row's value for a column MAL owns.

// animeCatalog is the anime page's merged fields. The source work is merged
// on its own (captureSourceWork), once the related entry is resolved.
func animeCatalog(malURL string, a *animerepo.Anime, adaptedFrom *parse.AdaptationEntry) (*catalog.Record, catalog.Values) {
	kind := taxonomy.MediaAnime
	vals := catalog.Values{}
	putStr(vals, catalog.FieldTitleEn, a.TitleEn)
	putStr(vals, catalog.FieldTitleNative, a.TitleJp)
	putStr(vals, catalog.FieldSynopsis, a.Synopsis)
	putStr(vals, catalog.FieldStatus, a.Status)
	putDate(vals, catalog.FieldStartDate, a.StartDate)
	putDate(vals, catalog.FieldEndDate, a.EndDate)
	putCount(vals, catalog.FieldEpisodes, a.Episodes)
	putStr(vals, catalog.FieldDuration, a.Duration)
	putImage(vals, a.ImageURL)

	rec := &catalog.Record{
		Ref:       catalog.Ref{Kind: kind, Source: taxonomy.SourceMyAnimeList, SourceID: malIDString(a.MalID)},
		URL:       malURL,
		Titles:    titles(nil, a.TitleEn, a.TitleJp, a.TitleSynonyms),
		Synopsis:  nonBlank(a.Synopsis),
		Format:    animeFormat(a.Type),
		Status:    statusEnum(kind, a.Status),
		StartDate: recordDate(a.StartDate),
		EndDate:   recordDate(a.EndDate),
		Episodes:  positive(a.Episodes),
		ImageURL:  nonBlank(a.ImageURL),
		Score:     score(a.Rating),
	}
	if adaptedFrom != nil {
		if id := parse.MalIDFromURL(StripQuery(adaptedFrom.Href)); id != nil {
			rec.Relations = append(rec.Relations, catalog.Relation{Type: "source", Ref: catalog.Ref{
				Kind: taxonomy.MediaWork, Source: taxonomy.SourceMyAnimeList, SourceID: strconv.Itoa(*id),
			}})
		}
	}
	return rec, vals
}

// workCatalog is the manga page's merged fields.
func workCatalog(malURL string, w *workrepo.Work) (*catalog.Record, catalog.Values) {
	kind := taxonomy.MediaWork
	vals := catalog.Values{}
	putStr(vals, catalog.FieldTitleRomaji, w.TitleRomaji)
	putStr(vals, catalog.FieldTitleEn, w.TitleEn)
	putStr(vals, catalog.FieldTitleNative, w.TitleJp)
	putStr(vals, catalog.FieldSynopsis, w.Synopsis)
	putStr(vals, catalog.FieldStatus, w.Status)
	putDate(vals, catalog.FieldStartDate, w.PublishedFrom)
	putDate(vals, catalog.FieldEndDate, w.PublishedTo)
	putCount(vals, catalog.FieldChapters, w.Chapters)
	putCount(vals, catalog.FieldVolumes, w.Volumes)
	putImage(vals, w.ImageURL)

	var format *string
	if w.Type != nil {
		f := "MANGA"
		switch *w.Type {
		case workrepo.TypeLightNovel, workrepo.TypeNovel, workrepo.TypeWebNovel:
			f = "NOVEL"
		case workrepo.TypeOneShot:
			f = "ONE_SHOT"
		}
		format = &f
	}
	rec := &catalog.Record{
		Ref:       catalog.Ref{Kind: kind, Source: taxonomy.SourceMyAnimeList, SourceID: malIDString(w.MalID)},
		URL:       malURL,
		Titles:    titles(w.TitleRomaji, w.TitleEn, w.TitleJp, w.TitleSynonyms),
		Synopsis:  nonBlank(w.Synopsis),
		Format:    format,
		Status:    statusEnum(kind, w.Status),
		StartDate: recordDate(w.PublishedFrom),
		EndDate:   recordDate(w.PublishedTo),
		Chapters:  positive(w.Chapters),
		Volumes:   positive(w.Volumes),
		ImageURL:  nonBlank(w.ImageURL),
		Score:     w.Score,
	}
	return rec, vals
}

// mergeSourceWork points animeID at workID: through the catalog when there
// is one (MAL's relation competes with AniList's and a locked column stays),
// else straight to the column. The debug line says what the merge did.
func mergeSourceWork(ctx context.Context, d *Deps, animeID, workID string) error {
	if d.Catalog == nil {
		if err := d.Anime.SetSourceWork(ctx, animeID, workID); err != nil {
			return err
		}
		d.Log.Debug(ctx, "Linked anime %s to work %s", animeID, workID)
		return nil
	}
	plan, err := d.Catalog.SetField(ctx, taxonomy.MediaAnime, animeID, taxonomy.SourceMyAnimeList, catalog.FieldSourceWork, workID)
	if err != nil {
		return err
	}
	col := catalog.Column(taxonomy.MediaAnime, catalog.FieldSourceWork)
	for _, c := range plan.Changes {
		if c.Column == col {
			if c.New == workID {
				d.Log.Debug(ctx, "Linked anime %s to work %s", animeID, workID)
			} else {
				d.Log.Debug(ctx, "Anime %s source work set to %v from %s, not MAL's work %s", animeID, c.New, c.Source, workID)
			}
			return nil
		}
	}
	for _, l := range plan.Locked {
		if l == col {
			d.Log.Debug(ctx, "Anime %s source work is locked; MAL's work %s not linked", animeID, workID)
			return nil
		}
	}
	d.Log.Debug(ctx, "Anime %s source work unchanged (already set, or another source's relation wins over MAL's work %s)", animeID, workID)
	return nil
}

// mergedColumns is what the scrape leaves out of its write to an existing
// row (none without a catalog).
func mergedColumns(d *Deps, kind taxonomy.MediaKind) []string {
	if d.Catalog == nil {
		return nil
	}
	return d.Catalog.MergedColumns(kind)
}

// putStr trims, as catalog.RecordValues does reading the stored record
// back: otherwise a value with stray whitespace would differ from MAL's own
// record and the column would flip on every scrape and sync.
func putStr(v catalog.Values, f catalog.Field, s *string) {
	if s == nil {
		return
	}
	if t := strings.TrimSpace(*s); t != "" {
		v[f] = t
	}
}

func putCount(v catalog.Values, f catalog.Field, n *int) {
	if n != nil && *n != 0 {
		v[f] = *n
	}
}

func putDate(v catalog.Values, f catalog.Field, t *time.Time) {
	if t != nil && !t.IsZero() {
		v[f] = *t
	}
}

// putImage trims the URL, as putStr does and for the same reason.
func putImage(v catalog.Values, u *string) {
	if u == nil {
		return
	}
	if t := strings.TrimSpace(*u); t != "" {
		v[catalog.FieldImage] = catalog.Image{URL: t, Width: catalog.NominalImageWidth(taxonomy.SourceMyAnimeList)}
	}
}

func titles(romaji, en, jp *string, synonyms []string) []catalog.Title {
	var out []catalog.Title
	add := func(lang string, s *string) {
		if s != nil && strings.TrimSpace(*s) != "" {
			out = append(out, catalog.Title{Lang: lang, Text: *s})
		}
	}
	add("romaji", romaji)
	add("en", en)
	add("ja", jp)
	for _, s := range synonyms {
		s := s
		add("synonym", &s)
	}
	return out
}

func statusEnum(kind taxonomy.MediaKind, s *string) *string {
	if s == nil {
		return nil
	}
	if e := catalog.StatusEnum(kind, *s); e != "" {
		return &e
	}
	return nil
}

var animeFormats = map[string]string{
	"TV": "TV", "Movie": "MOVIE", "OVA": "OVA", "ONA": "ONA", "Special": "SPECIAL",
	"TV Special": "SPECIAL", "Music": "MUSIC", "PV": "MUSIC", "CM": "SPECIAL",
}

func animeFormat(t *string) *string {
	if t == nil {
		return nil
	}
	if f, ok := animeFormats[*t]; ok {
		return &f
	}
	return nil
}

func recordDate(t *time.Time) *catalog.Date {
	if t == nil || t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &catalog.Date{Year: u.Year(), Month: int(u.Month()), Day: u.Day()}
}

func positive(n *int) *int {
	if n == nil || *n <= 0 {
		return nil
	}
	return n
}

func nonBlank(s *string) *string {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	return s
}

func score(s *string) *float64 {
	if s == nil {
		return nil
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(*s), 64)
	if err != nil {
		return nil
	}
	return &f
}

func malIDString(id *int) string {
	if id == nil {
		return ""
	}
	return strconv.Itoa(*id)
}

var reAnimePageID = regexp.MustCompile(`/anime/(\d+)`)

// animeMalID is the MAL id in an anime URL, as the anime service reads it.
func animeMalID(u string) *int {
	m := reAnimePageID.FindStringSubmatch(u)
	if m == nil {
		return nil
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return nil
	}
	return &n
}

// resolveLinked is the anime or work (t) a MAL href names, as both sides of
// the source-work link resolve it: the link as written when it names a row
// that exists (an id that is not a uuid names none), else the oldest
// recorded link for the same MAL id, under any slug form, whose row exists
// (linkrepo.FirstLive). The other page records its own URL, which can differ
// from the href this page shows. "" when none.
func resolveLinked(ctx context.Context, d *Deps, link string, t linkrepo.RecordType) (string, error) {
	alive := func(ctx context.Context, id string) (bool, error) {
		if !linkrepo.IsRowID(id) {
			return false, nil
		}
		if t == linkrepo.RecordManga {
			w, err := d.Works.FindByID(ctx, id)
			return w != nil, err
		}
		a, err := d.Anime.FindByID(ctx, id)
		return a != nil, err
	}
	resolved, err := d.Links.Resolve(ctx, link)
	if err != nil {
		return "", err
	}
	if resolved != nil && resolved.RecordID != "" {
		ok, err := alive(ctx, resolved.RecordID)
		switch {
		case err != nil:
			return "", err
		case ok:
			return resolved.RecordID, nil
		case !linkrepo.IsRowID(resolved.RecordID):
			d.Log.Debug(ctx, "Skipping %s: it names %q, which is not a row id", link, resolved.RecordID)
		default:
			d.Log.Debug(ctx, "Skipping %s: %s %s no longer exists", link, rowNoun(t), resolved.RecordID)
		}
	}
	var malID *int
	if t == linkrepo.RecordManga {
		malID = parse.MalIDFromURL(link)
	} else {
		malID = animeMalID(link)
	}
	if malID == nil {
		return "", nil
	}
	return d.Links.LiveMalIDTarget(ctx, t, *malID, alive)
}

func rowNoun(t linkrepo.RecordType) string {
	if t == linkrepo.RecordManga {
		return "work"
	}
	return "anime"
}
