package myanimelist

import (
	"context"
	"fmt"

	"github.com/PuerkitoBio/goquery"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/crawler"
	animerepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_season"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/services/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist/parse"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// animePageScraper scrapes an anime page into the anime table, links it to
// the work it adapts, records its season, and queues its cast and episode
// lists. The Node scraper's scrapeAnimePage.
type animePageScraper struct {
	d *Deps
}

// NewAnimePageScraper is the handler for /anime/<id>. Its data carries url
// and, from a season crawl, seasonYear.
func NewAnimePageScraper(deps *Deps) crawler.Handler {
	return &animePageScraper{d: deps}
}

func (s *animePageScraper) Handle(ctx context.Context, data progress.Data) error {
	d := s.d
	url := data.URL()
	seasonYear := data.String("seasonYear")
	d.Log.Debug(ctx, "Collecting anime on page %s", url)

	page, err := d.Loader.Load(ctx, url, fetch.Options{BlockScripts: true})
	if err != nil {
		return err
	}
	if page.Partial {
		d.Log.Warn(ctx, "Continuing with partial page load for anime: %s", url)
	}

	parsed, err := parse.ReadAnimePage(page.Doc)
	if err != nil {
		return err
	}
	d.Log.Debug(ctx, "rankContent: %s", orNull(parsed.RankContent))

	label := firstNonEmpty(parsed.TitleEn, parsed.TitleJp)
	progress.LabelCurrentItem(ctx, label)
	name := label
	if name == "" {
		name = "Unknown"
	}

	malURL := StripQuery(url)
	scraped := toAnime(parsed)
	scraped.MalID = animeMalID(malURL)
	// Without a MAL id there is no catalog record to merge, so every column
	// is written as before.
	var merged []string
	if scraped.MalID != nil {
		merged = mergedColumns(d, taxonomy.MediaAnime)
	}
	source := ""
	if parsed.Source != nil {
		source = *parsed.Source
	}
	var rec *catalog.Record
	var vals catalog.Values
	if len(merged) > 0 {
		adaptedFrom := parse.PickSourceAdaptation(parse.ReadAdaptations(page.Doc), source)
		rec, vals = animeCatalog(malURL, scraped, adaptedFrom)
	}
	var res *anime.MalUpsert
	// duplicate is a matched row the scrape left for the external_id's
	// title, already reported as a possible duplicate.
	duplicate := ""
	// firstRepointed is the row the first write moved the MAL link off
	// (to firstMatched), before the loop moved on from it; foreign is the
	// title the loop moved to.
	var firstRepointed, firstMatched, firstBy, foreign string
	for attempt := 0; ; attempt++ {
		if res, err = d.Anime.UpsertFromMyAnimeList(ctx, scraped, malURL, name, merged); err != nil {
			return err
		}
		if rec == nil {
			break
		}
		plan, err := d.Catalog.Merge(ctx, res.Anime.ID, rec, vals, res.Created)
		if err != nil {
			return err
		}
		if plan.Foreign == "" {
			break
		}
		if attempt > 0 {
			// Matched again and still not the external_id's title: undo
			// this write's identity (a created row goes, a matched one gets
			// its mal_id back) and leave the item for a clean retry, so
			// retries never pile up rows.
			// A revived row (a deleted row's id a link still names) is
			// deleted alone: the links naming it predate this scrape.
			if res.Revived {
				if err := d.Anime.Delete(ctx, res.Anime.ID); err != nil {
					return err
				}
			} else if res.Created {
				if err := d.Anime.DeleteCreated(ctx, res.Anime.ID); err != nil {
					return err
				}
			} else if _, err := d.Anime.RestoreMalID(ctx, res.Anime.ID, *scraped.MalID, res.PreviousMalID); err != nil {
				return err
			}
			// This write moved the MAL link off a live row: put it back.
			if res.RepointedFrom != "" {
				if _, err := d.Links.RecordByLink(ctx, linkrepo.UpsertInput{Name: name, Link: malURL, Type: linkrepo.RecordAnime, AnimeID: res.RepointedFrom}); err != nil {
					return err
				}
			}
			return fmt.Errorf("MyAnimeList id for %s belongs to anime %s, but the scrape matched anime %s", malURL, plan.Foreign, res.Anime.ID)
		}
		// external_id names another live title. The service matches by
		// external_id first, so this is the race window: another worker
		// recorded it between this scrape's match and its merge. Match
		// again, which now finds that title by external_id, so every write
		// below goes to it.
		firstRepointed, firstMatched, firstBy, foreign = res.RepointedFrom, res.Anime.ID, res.MatchedBy, plan.Foreign
		if res.Created {
			// The row this scrape just inserted is a duplicate nothing else
			// refers to yet.
			if err := d.Anime.Delete(ctx, res.Anime.ID); err != nil {
				return err
			}
			d.Log.Info(ctx, "Anime %s for %s was created by another scrape first; dropped the duplicate %s", plan.Foreign, malURL, res.Anime.ID)
		} else {
			// A matched row is kept, but the write above gave it this MAL
			// id: put back the mal_id it had, or mal_id lookups keep
			// finding it. The MAL link moves to the external_id's title on
			// the next match. Its other non-merged columns from that write
			// stay until its own page is scraped.
			restored, err := d.Anime.RestoreMalID(ctx, res.Anime.ID, *scraped.MalID, res.PreviousMalID)
			if err != nil {
				return err
			}
			cleared := restoreSuffix(restored, res.PreviousMalID)
			d.Log.Info(ctx, "Anime %s for %s is the MyAnimeList id's title (external_id); the scrape matched anime %s by %s and moves to %s; %s may be a duplicate%s",
				plan.Foreign, malURL, res.Anime.ID, res.MatchedBy, plan.Foreign, res.Anime.ID, cleared)
			duplicate = res.Anime.ID
		}
	}
	saved := res.Anime
	// The first write's repoint, unless that row is already reported (the
	// row left behind, or the final repoint below) or is the title the
	// scrape converged on.
	if firstRepointed != "" && firstRepointed != duplicate && firstRepointed != saved.ID &&
		firstRepointed != foreign && firstRepointed != res.RepointedFrom {
		d.Log.Info(ctx, "Repointed MyAnimeList link %s from anime %s to anime %s (matched by %s) before the scrape moved to %s; %s may be a duplicate",
			malURL, firstRepointed, firstMatched, firstBy, saved.ID, firstRepointed)
	}
	// The row the loop left is reported once, there.
	if res.RepointedFrom != "" && res.RepointedFrom != duplicate {
		// Resolved here, so not a warning: external_id (the catalog's match)
		// wins and the link follows it. The other row is likely a duplicate.
		// Logged for the final match only: a row dropped above is no
		// duplicate of anything.
		d.Log.Info(ctx, "Repointed MyAnimeList link %s from anime %s to anime %s (matched by %s); %s may be a duplicate",
			malURL, res.RepointedFrom, saved.ID, res.MatchedBy, res.RepointedFrom)
	}
	d.Log.Debug(ctx, "Anime %s for %s: %s", saved.ID, malURL, res.MatchedBy)

	// The page's title, as the log lines always named it: the row's
	// title_en can be another source's after the merge.
	titleEn := scraped.TitleEn
	if titleEn == nil {
		titleEn = saved.TitleEn
	}
	title := orUndefined(titleEn)

	s.captureSourceWork(ctx, page.Doc, saved.ID, source)
	recordTags(ctx, d, page.Doc, taxonomy.MediaAnime, saved.ID)

	if seasonYear != "" && saved.ID != "" {
		if err := d.Anime.AddSeason(ctx, saved.ID, seasonYear, anime_season.StatusUnknown); err != nil {
			d.Log.Error(ctx, "Error adding season %s for %s: %s", seasonYear, title, err)
		} else {
			d.Log.Debug(ctx, "Added season %s for anime: %s", seasonYear, title)
		}
	}

	// The follow-ups are queued with the page's URL as it came, query and
	// all, as Node did.
	if d.DataTypes.Has(DataCharacters) {
		d.Queue.Queue(ctx, progress.Data{"url": url, "id": saved.ID, "type": "characters_staff"})
		d.Log.Debug(ctx, "Queued character/staff scraping for %s", title)
	} else {
		d.Log.Debug(ctx, "Skipping character/staff scraping for %s (not in --data)", title)
	}

	if d.DataTypes.Has(DataEpisodes) {
		d.Queue.Queue(ctx, progress.Data{"url": url, "id": saved.ID, "type": "episodes"})
		d.Log.Info(ctx, "Queued episode scraping for %s", title)
	} else {
		d.Log.Debug(ctx, "Skipping episode scraping for %s (not in --data)", title)
	}

	d.Log.Info(ctx, "Recording successful scrape: %s", url)
	return d.Records.RecordSuccess(url)
}

// captureSourceWork links the anime to the work it adapts, if Related
// Entries and the sidebar's Source pick one. A work not scraped yet is kept
// as an unresolved manga link, so a later pass resolves it. Failing here
// does not fail the anime: it is logged as a warning.
func (s *animePageScraper) captureSourceWork(ctx context.Context, doc *goquery.Document, animeID, source string) {
	if animeID == "" {
		return
	}
	if err := s.linkSourceWork(ctx, doc, animeID, source); err != nil {
		s.d.Log.Warn(ctx, "Could not capture source work for anime %s: %s", animeID, err)
	}
}

func (s *animePageScraper) linkSourceWork(ctx context.Context, doc *goquery.Document, animeID, source string) error {
	picked := parse.PickSourceAdaptation(parse.ReadAdaptations(doc), source)
	if picked == nil {
		return nil
	}
	link := StripQuery(picked.Href)

	workID, err := s.resolveWork(ctx, link)
	if err != nil {
		return err
	}
	if workID != "" {
		return mergeSourceWork(ctx, s.d, animeID, workID)
	}

	if _, err := s.d.Links.RecordByLink(ctx, linkrepo.UpsertInput{Name: picked.Title, Link: link, Type: linkrepo.RecordManga}); err != nil {
		return err
	}
	s.d.Log.Debug(ctx, "Recorded unresolved source work %s for anime %s", link, animeID)
	return nil
}

func (s *animePageScraper) resolveWork(ctx context.Context, link string) (string, error) {
	return resolveLinked(ctx, s.d, link, linkrepo.RecordManga)
}

// toAnime is Node's parsedData. mal_id is filled in from the URL by the
// anime service.
func toAnime(p *parse.AnimePage) *animerepo.Anime {
	return &animerepo.Anime{
		ImageURL:      p.ImageURL,
		Ranking:       p.Ranking,
		AnidbID:       p.AnidbID,
		TitleEn:       p.TitleEn,
		TitleJp:       p.TitleJp,
		TitleSynonyms: listOrNil(p.TitleSynonyms),
		Type:          p.Type,
		Episodes:      p.Episodes,
		Status:        p.Status,
		StartDate:     p.StartDate,
		EndDate:       p.EndDate,
		Genres:        types.JSONList(p.Genres),
		Duration:      p.Duration,
		Broadcast:     p.Broadcast,
		Licensors:     listOrNil(p.Licensors),
		Studios:       listOrNil(p.Studios),
		Source:        p.Source,
		Synopsis:      p.Synopsis,
		Rating:        p.Rating,
	}
}

func listOrNil(l []string) types.JSONList {
	if l == nil {
		return nil
	}
	return types.JSONList(l)
}

func firstNonEmpty(ps ...*string) string {
	for _, p := range ps {
		if p != nil && *p != "" {
			return *p
		}
	}
	return ""
}

// orUndefined and orNull print a missing value the way Node's template
// strings did, so the log lines read the same.
func orUndefined(p *string) string {
	if p == nil {
		return "undefined"
	}
	return *p
}

func orNull(p *string) string {
	if p == nil {
		return "null"
	}
	return *p
}
