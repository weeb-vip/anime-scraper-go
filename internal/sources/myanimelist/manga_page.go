package myanimelist

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/crawler"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	workrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/services/work"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist/parse"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// mangaPageScraper scrapes a MAL manga page into a work row.
//
// The manga family -- manga, light novels, novels, manhwa, manhua, one-shots
// -- all live at /manga/<id> and differ only by Type, so this one handler
// covers every source MAL knows an anime can be adapted from.
type mangaPageScraper struct {
	d *Deps
}

// NewMangaPageScraper is the handler for /manga/<id> pages.
func NewMangaPageScraper(deps *Deps) crawler.Handler {
	return &mangaPageScraper{d: deps}
}

var rePeopleLink = regexp.MustCompile(`/people/\d+`)

func (s *mangaPageScraper) Handle(ctx context.Context, data progress.Data) error {
	d := s.d
	url := data.URL()
	d.Log.Debug(ctx, "Scraping manga page %s", url)

	page, err := d.Loader.Load(ctx, url, fetch.Options{BlockScripts: true})
	if err != nil {
		// The Node scraper carried on with whatever the browser had and then
		// failed the item on the missing title; failing it on the load error
		// is the same outcome with the real reason (and a 404 stays failed).
		return fmt.Errorf("loading manga page %s: %w", url, err)
	}
	if page.Partial {
		d.Log.Warn(ctx, "Continuing with partial page load for manga: %s", url)
	}
	doc := page.Doc

	rows := parse.ReadSidebar(doc)

	// The heading's own text; og:title carries the same string and lives in
	// <head>, so it survives a partial load.
	var titleRomaji *string
	if t := parse.ReadRomajiTitle(doc); t != "" {
		titleRomaji = &t
	} else if og := s.attr(doc, `meta[property="og:title"]`, "content"); og != nil && *og != "" {
		t := strings.TrimSpace(*og)
		titleRomaji = &t
	}

	// Falls back to the heading, as the anime page does: a row whose only
	// name is in kana is unslugable and unsearchable.
	titleEn := mangaOptional(parse.RowText(rows, "english"))
	if titleEn == nil {
		titleEn = titleRomaji
	}
	titleJp := mangaOptional(parse.RowText(rows, "japanese"))

	// A page with no title at all did not load properly; retrying beats
	// writing an empty row.
	if mangaString(titleEn) == "" && titleJp == nil {
		return errors.New("No title of any kind, should retry")
	}

	imageURL := s.attr(doc, ".leftside img", "src")
	if mangaString(imageURL) == "" {
		imageURL = s.attr(doc, `meta[property="og:image"]`, "content")
	}

	synopsis := s.text(doc, `span[itemprop="description"]`)
	rankContent := s.text(doc, ".numbers.ranked strong")
	scoreLabel := s.text(doc, ".score .score-label")

	publishedFrom, publishedTo := parse.ParsePublished(parse.RowText(rows, "published"))

	sanitizedURL := StripQuery(url)
	workType := parse.ToWorkType(parse.RowText(rows, "type"))

	scraped := &workrepo.Work{
		MalID:       parse.MalIDFromURL(sanitizedURL),
		Type:        &workType,
		TitleEn:     titleEn,
		TitleRomaji: titleRomaji,
		TitleJp:     titleJp,
		// Synonyms are the one list MAL leaves as comma-separated text.
		TitleSynonyms: parse.CleanScrapedList(strings.Split(parse.RowText(rows, "synonyms"), ",")),
		Synopsis:      synopsis,
		ImageURL:      imageURL,
		Status:        mangaOptional(parse.RowText(rows, "status")),
		Volumes:       parse.MalInt(parse.RowText(rows, "volumes")),
		Chapters:      parse.MalInt(parse.RowText(rows, "chapters")),
		PublishedFrom: publishedFrom,
		PublishedTo:   publishedTo,
		// MAL writes an absent serialization as "None", and demographic is
		// missing on light novels.
		Demographic:   mangaOptional(strings.Join(parse.CleanScrapedList(parse.RowList(rows, "demographic")), ", ")),
		Serialization: mangaOptional(strings.Join(parse.CleanScrapedList(parse.RowList(rows, "serialization")), ", ")),
		Authors:       parse.CleanScrapedList(parse.RowList(rows, "authors")),
		Score:         parse.MalNumber(mangaString(scoreLabel)),
		Ranking:       parse.MalInt(mangaString(rankContent)),
		Members:       parse.MalInt(parse.RowText(rows, "members")),
		Favorites:     parse.MalInt(parse.RowText(rows, "favorites")),
	}
	// Without a MAL id there is no catalog record to merge, so every column
	// is written as before.
	var merged []string
	if scraped.MalID != nil {
		merged = mergedColumns(d, taxonomy.MediaWork)
	}
	var rec *catalog.Record
	var vals catalog.Values
	if len(merged) > 0 {
		rec, vals = workCatalog(sanitizedURL, scraped)
	}
	var res *work.WorkUpsert
	// duplicate is a matched work the scrape left for the external_id's
	// title, already reported as a possible duplicate.
	duplicate := ""
	// firstHeldBy is the work that held the MAL id when the first write
	// went to firstMatched (which the loop then left).
	var firstHeldBy, firstMatched, firstBy string
	for attempt := 0; ; attempt++ {
		var err error
		if res, err = d.Works.UpsertFromMyAnimeList(ctx, scraped, sanitizedURL, merged); err != nil {
			return err
		}
		if rec == nil {
			break
		}
		plan, err := d.Catalog.Merge(ctx, res.Work.ID, rec, vals, res.Created)
		if err != nil {
			return err
		}
		if plan.Foreign == "" {
			break
		}
		if attempt > 0 {
			// Undo this write's identity and leave the item for a clean
			// retry, as on the anime page. No link is recorded yet.
			if res.Created {
				if err := d.Works.Delete(ctx, res.Work.ID); err != nil {
					return err
				}
			} else if _, err := restoreWorkMalID(ctx, d, res, *scraped.MalID); err != nil {
				return err
			}
			return fmt.Errorf("MyAnimeList id for %s belongs to work %s, but the scrape matched work %s", sanitizedURL, plan.Foreign, res.Work.ID)
		}
		// external_id names another live work, recorded since the
		// service's match (which tries external_id first): match again (by
		// external_id now) so the link, authors, tags and adaptations go to
		// it, as on the anime page.
		if res.Created {
			if err := d.Works.Delete(ctx, res.Work.ID); err != nil {
				return err
			}
			d.Log.Info(ctx, "Work %s for %s was created by another scrape first; dropped the duplicate %s", plan.Foreign, sanitizedURL, res.Work.ID)
		} else {
			// A matched work is kept, but the write above may have given
			// it this mal_id (unique): put back the one it had, so the
			// external_id's work takes it on the next match instead of
			// finding it held.
			cleared, err := restoreWorkMalID(ctx, d, res, *scraped.MalID)
			if err != nil {
				return err
			}
			if res.MalIDHeldBy != "" {
				firstHeldBy, firstMatched, firstBy = res.MalIDHeldBy, res.Work.ID, res.MatchedBy
			}
			d.Log.Info(ctx, "Work %s for %s is the MyAnimeList id's title (external_id); the scrape matched work %s by %s and moves to %s; %s may be a duplicate%s",
				plan.Foreign, sanitizedURL, res.Work.ID, res.MatchedBy, plan.Foreign, res.Work.ID, cleared)
			duplicate = res.Work.ID
		}
	}
	w := res.Work
	d.Log.Debug(ctx, "Work %s for %s: %s", w.ID, sanitizedURL, res.MatchedBy)
	// The work the loop left is reported once, there.
	// Skipped when it is the work the scrape moved to (which holds the id
	// rightly) or the one the final match reports below.
	if firstHeldBy != "" && firstHeldBy != duplicate && firstHeldBy != w.ID && firstHeldBy != res.MalIDHeldBy {
		d.Log.Info(ctx, "MAL id of %s is held by work %s; work %s (matched by %s) was updated without it before the scrape moved to %s; %s may be a duplicate",
			sanitizedURL, firstHeldBy, firstMatched, firstBy, w.ID, firstHeldBy)
	}
	if res.MalIDHeldBy != "" && res.MalIDHeldBy != duplicate {
		d.Log.Info(ctx, "MAL id of %s is held by work %s; work %s (matched by %s) updated without it; %s may be a duplicate",
			sanitizedURL, res.MalIDHeldBy, w.ID, res.MatchedBy, res.MalIDHeldBy)
	}

	name := mangaString(titleEn)
	if name == "" {
		name = mangaString(titleJp)
	}

	// Record the URL against the work, so an anime page naming this manga
	// resolves to it.
	// Keyed on the URL alone: a name match would rewrite another title's
	// link (remakes share names).
	repointed, err := d.Works.RecordLink(ctx, name, sanitizedURL, w.ID)
	if err != nil {
		return err
	}
	if repointed != "" && repointed != duplicate {
		d.Log.Info(ctx, "Repointed MyAnimeList link %s from work %s to work %s (matched by %s); %s may be a duplicate",
			sanitizedURL, repointed, w.ID, res.MatchedBy, repointed)
	}

	s.recordAuthorLinks(ctx, rows, w.ID)
	recordTags(ctx, d, doc, taxonomy.MediaWork, w.ID)
	s.linkAdaptedAnime(ctx, doc, w.ID, parse.RowText(rows, "type"))

	// Characters are their own task, as on the anime side, so --data can
	// skip them.
	if d.DataTypes.Has(DataCharacters) {
		d.Queue.Queue(ctx, progress.Data{
			"url":  sanitizedURL,
			"id":   w.ID,
			"type": "manga_characters",
		})
		d.Log.Debug(ctx, "Queued character scraping for work %s", w.ID)
	}

	d.Log.Info(ctx, "Recording successful scrape: %s", sanitizedURL)
	if err := d.Records.RecordSuccess(sanitizedURL); err != nil {
		return err
	}
	d.Log.Info(ctx, "Scraped manga %s (%s)", name, w.ID)
	return nil
}

// recordAuthorLinks stores each author's /people/<id> URL against their name,
// unresolved until that person is scraped. The id in the URL is stable where
// the romanised name is not.
func (s *mangaPageScraper) recordAuthorLinks(ctx context.Context, rows []parse.SidebarRow, workID string) {
	names := parse.RowList(rows, "authors")
	hrefs := parse.RowHrefs(rows, "authors")

	for i, raw := range hrefs {
		href := StripQuery(Absolute(raw))
		// Only people links: a link we cannot key on is worse than none.
		if !rePeopleLink.MatchString(href) {
			continue
		}
		name := href
		if i < len(names) && names[i] != "" {
			name = names[i]
		}
		if _, err := s.d.Links.RecordByLink(ctx, linkrepo.UpsertInput{
			Name: name,
			Link: href,
			Type: linkrepo.RecordStaff,
		}); err != nil {
			// One unrecordable author is not a reason to fail a scraped work.
			s.d.Log.Warn(ctx, "Could not record author link %s for work %s: %s", href, workID, err)
		}
	}
}

// linkAdaptedAnime points the anime this work was adapted into back at it.
//
// MAL's "Adaptation" is symmetric -- the Spice & Wolf manga lists anime that
// adapt the light novel -- so each link is checked against the anime's own
// Source first, and a contradicting one is skipped rather than guessed at.
func (s *mangaPageScraper) linkAdaptedAnime(ctx context.Context, doc *goquery.Document, workID, workType string) {
	d := s.d
	if err := s.linkAdaptedAnimeErr(ctx, doc, workID, workType); err != nil {
		// Losing the back-link is not a reason to lose the scraped work.
		d.Log.Warn(ctx, "Could not link adapted anime for work %s: %s", workID, err)
	}
}

func (s *mangaPageScraper) linkAdaptedAnimeErr(ctx context.Context, doc *goquery.Document, workID, workType string) error {
	d := s.d
	for _, candidate := range parse.PickAnimeAdaptations(parse.ReadAdaptations(doc)) {
		link := StripQuery(candidate.Href)
		animeID, err := resolveLinked(ctx, d, link, linkrepo.RecordAnime)
		if err != nil {
			return err
		}
		if animeID == "" {
			// Not in the catalogue yet (or only under a legacy id): the
			// anime scrape resolves this from its side when it gets there.
			continue
		}

		source, err := d.Anime.Source(ctx, animeID)
		if err != nil {
			return err
		}
		if !parse.SourceMatchesWorkType(source, workType) {
			shownSource, shownType := source, workType
			if shownSource == "" {
				shownSource = "unknown"
			}
			if shownType == "" {
				shownType = "null"
			}
			d.Log.Debug(ctx, "Skipping %s: source %s does not match work type %s", link, shownSource, shownType)
			continue
		}

		if err := mergeSourceWork(ctx, d, animeID, workID); err != nil {
			return err
		}
	}
	return nil
}

// text is pageFindOne(sel, 'textContent'): nil when nothing matches.
func (s *mangaPageScraper) text(doc *goquery.Document, sel string) *string {
	if !parse.Exists(doc, sel) {
		return nil
	}
	t := parse.FindText(doc, sel)
	return &t
}

// attr is pageFindOne(sel, attr): nil when nothing matches or the attribute
// is absent.
func (s *mangaPageScraper) attr(doc *goquery.Document, sel, attr string) *string {
	v, ok := doc.Find(sel).First().Attr(attr)
	if !ok {
		return nil
	}
	return &v
}

// mangaOptional is a pointer to s, or nil for "".
func mangaOptional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func mangaString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// restoreWorkMalID gives a matched work back the mal_id it had before the
// scrape wrote malID to it, and returns the suffix for the line reporting
// the work. When that id cannot be restored (another work holds it by now:
// work.mal_id is unique) the work is left with none, which the scraper
// resolves itself: logged at Info with the reason, and no suffix.
func restoreWorkMalID(ctx context.Context, d *Deps, res *work.WorkUpsert, malID int) (string, error) {
	r, err := d.Works.RestoreMalID(ctx, res.Work.ID, malID, res.PreviousMalID)
	if err != nil {
		return "", err
	}
	if r.Reason != "" {
		d.Log.Info(ctx, "Work %s is left without a mal_id: %s", res.Work.ID, r.Reason)
		return "", nil
	}
	return restoreSuffix(r.Changed, res.PreviousMalID), nil
}

// restoreSuffix says what giving a row its mal_id back did.
func restoreSuffix(changed bool, prev *int) string {
	switch {
	case !changed:
		return ""
	case prev == nil:
		return " (its mal_id cleared)"
	default:
		return " (its previous mal_id restored)"
	}
}
