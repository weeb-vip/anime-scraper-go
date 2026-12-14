package myanimelist

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/PuerkitoBio/goquery"

	"github.com/weeb-vip/anime-scraper-go/internal/crawler"
	animerepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_season"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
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

func (s *animePageScraper) Handle(ctx context.Context, data progress.Data) (err error) {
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
	// With a merge, mal_id is not written by the upsert: a row this scrape
	// creates claims it before the merge (so a lost claim drops the row
	// before the catalog writes anything for it), a matched row only once
	// the catalog confirms it is the MAL id's title.
	skip := merged
	if len(merged) > 0 {
		skip = append(slices.Clip(merged), "mal_id")
	}
	res, err := d.Anime.UpsertFromMyAnimeList(ctx, scraped, malURL, name, skip)
	if err != nil {
		return err
	}
	saved := res.Anime
	d.Log.Debug(ctx, "Anime %s for %s: %s", saved.ID, malURL, res.MatchedBy)
	// A row this scrape created is not kept until the merge confirms it:
	// until then any failure (the merge's error, a timeout) drops it, so
	// the retry starts clean. Its link keeps naming the id, which the
	// retry revives.
	drop := ""
	if len(merged) > 0 && res.Created {
		drop = saved.ID
	}
	defer func() {
		if err != nil && drop != "" {
			if derr := d.Anime.DeleteCreated(context.WithoutCancel(ctx), drop, ""); derr != nil {
				err = errors.Join(err, derr)
			}
		}
	}()

	source := ""
	if parsed.Source != nil {
		source = *parsed.Source
	}
	if len(merged) > 0 {
		if res.Created {
			// anime.mal_id is unique. Claimed before the merge commits
			// anything for the new row: when another row took the MAL id
			// since the match, this row would be a duplicate nothing
			// finds, so it is dropped (its MAL link moved to the holder)
			// with nothing in the catalog naming it, and the retry
			// scrapes onto the holder.
			heldBy, err := d.Anime.ClaimMalID(ctx, saved.ID, *scraped.MalID)
			if err != nil {
				return err
			}
			if heldBy != "" {
				drop = ""
				if err := d.Anime.DeleteCreated(ctx, saved.ID, heldBy); err != nil {
					return err
				}
				return fmt.Errorf("MAL anime %d is held by anime %s; dropped the anime %s this scrape created; retry will scrape onto it",
					*scraped.MalID, heldBy, saved.ID)
			}
		}
		adaptedFrom := parse.PickSourceAdaptation(parse.ReadAdaptations(page.Doc), source)
		rec, vals := animeCatalog(malURL, scraped, adaptedFrom)
		plan, err := d.Catalog.Merge(ctx, saved.ID, rec, vals, res.Created)
		if err != nil {
			return err
		}
		if plan.Foreign != "" {
			// external_id gives the MAL id to another live title, recorded
			// since this scrape's match (which tries external_id first).
			// Nothing more is written here: a row this scrape created is
			// dropped (its MAL link moves to that title), a matched one is
			// left as it is, and the item fails so its retry matches that
			// title by external_id.
			if res.Created {
				drop = ""
				if err := d.Anime.DeleteCreated(ctx, saved.ID, plan.Foreign); err != nil {
					return err
				}
			}
			return foreignError("anime", *scraped.MalID, plan.Foreign, saved.ID, res.Created)
		}
		if !res.Created && (saved.MalID == nil || *saved.MalID != *scraped.MalID) {
			// A matched row: never written over another row's mal_id;
			// updated without it (Info below).
			heldBy, err := d.Anime.ClaimMalID(ctx, saved.ID, *scraped.MalID)
			if err != nil {
				return err
			}
			res.MalIDHeldBy = heldBy
		}
		drop = ""
	}
	if res.MalIDHeldBy != "" {
		d.Log.Info(ctx, "MAL id of %s is held by anime %s; anime %s (matched by %s) updated without it; %s may be a duplicate",
			malURL, res.MalIDHeldBy, saved.ID, res.MatchedBy, res.MalIDHeldBy)
	}
	if res.RepointedFrom != "" {
		// Resolved here, so not a warning: external_id (the catalog's match)
		// wins and the link follows it. The other row is likely a duplicate.
		d.Log.Info(ctx, "Repointed MyAnimeList link %s from anime %s to anime %s (matched by %s); %s may be a duplicate",
			malURL, res.RepointedFrom, saved.ID, res.MatchedBy, res.RepointedFrom)
	}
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

// foreignError fails a MAL page whose MAL id the catalog gives to another
// title: the crawler's retry matches that title by external_id first.
func foreignError(kind string, malID int, owner, rowID string, created bool) error {
	what := fmt.Sprintf("%s %s (matched) left as it was", kind, rowID)
	if created {
		what = fmt.Sprintf("dropped the %s %s this scrape created", kind, rowID)
	}
	return fmt.Errorf("MAL %s %d belongs to %s %s; %s; retry will scrape onto it", kind, malID, kind, owner, what)
}
