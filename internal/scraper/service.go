package scraper

import (
	"context"
	"fmt"

	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
	"github.com/weeb-vip/anime-scraper-go/internal/services/scrape_record"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist"
)

// Starter starts runs; *RunFactory implements it.
type Starter interface {
	Start(ctx context.Context, opts RunOptions) (*Run, error)
}

// ScraperServiceImpl is one method per scrape the commands can run.
type ScraperServiceImpl interface {
	// CollectMyAnimeList walks MAL's anime ranking and records every link.
	CollectMyAnimeList(ctx context.Context, opts RunOptions) error
	// CollectMyAnimeListManga walks the manga ranking (pages of 50).
	CollectMyAnimeListManga(ctx context.Context, opts RunOptions, pages int) error
	// CollectNewlyAdded reads MAL's "just added" pages and records the links.
	CollectNewlyAdded(ctx context.Context, opts RunOptions) error
	// ScrapeMyAnimeList scrapes anime pages: the given URLs, or every anime
	// link recorded (only new ones with OnlyNew).
	ScrapeMyAnimeList(ctx context.Context, opts RunOptions, sel AnimeSelection) error
	// ScrapeMyAnimeListManga scrapes manga pages: the given URLs, or every
	// manga link recorded.
	ScrapeMyAnimeListManga(ctx context.Context, opts RunOptions, urls []string) error
	// ScrapeSeasonal scrapes one season's page and every anime on it.
	ScrapeSeasonal(ctx context.Context, opts RunOptions, seasonYear string) error
	// ScrapeYear re-scrapes every anime in the catalogue airing in year.
	ScrapeYear(ctx context.Context, opts RunOptions, year int) error
	// ScrapeItems runs the given pages of any kind: a run's retry.
	ScrapeItems(ctx context.Context, opts RunOptions, specs []ItemSpec) error
}

// AnimeSelection picks which anime pages ScrapeMyAnimeList loads.
type AnimeSelection struct {
	// URLs, when set, are scraped instead of the recorded links.
	URLs []string
	// Excluded URLs are skipped.
	Excluded []string
	// OnlyNew limits the recorded links to those created in the last Days.
	OnlyNew bool
	Days    int
}

type ScraperService struct {
	runs    Starter
	links   links.LinkServiceImpl
	records scrape_record.ScrapeRecordServiceImpl
	log     logger.Logger
}

func NewScraperService(runs Starter, linkService links.LinkServiceImpl, records scrape_record.ScrapeRecordServiceImpl, log logger.Logger) ScraperServiceImpl {
	return &ScraperService{runs: runs, links: linkService, records: records, log: log}
}

// crawl starts a run, queues data, waits for everything it leads to, and
// closes the run.
func (s *ScraperService) crawl(ctx context.Context, opts RunOptions, first []progress.Data) error {
	run, err := s.runs.Start(ctx, opts)
	if err != nil {
		return err
	}
	defer run.Close()
	for _, d := range first {
		run.Queue(ctx, d)
	}
	run.Wait()
	return nil
}

func urlData(urls []string) []progress.Data {
	out := make([]progress.Data, len(urls))
	for i, u := range urls {
		out[i] = progress.URLData(u)
	}
	return out
}

// withoutScraped drops the URLs the scrape record says are done, so a crawl
// that died part way resumes rather than starting over.
func (s *ScraperService) withoutScraped(ctx context.Context, urls []string) ([]string, error) {
	done, err := s.records.ScrapedURLs()
	if err != nil {
		return nil, err
	}
	out := urls[:0:0]
	for _, u := range urls {
		if !done[u] {
			out = append(out, u)
		}
	}
	if skipped := len(urls) - len(out); skipped > 0 {
		s.log.Info(ctx, "Resuming: skipping %d already-scraped URLs, %d remaining", skipped, len(out))
	}
	return out, nil
}

func (s *ScraperService) CollectMyAnimeList(ctx context.Context, opts RunOptions) error {
	return s.crawl(ctx, opts, urlData(myanimelist.AnimeRankingURLs()))
}

func (s *ScraperService) CollectMyAnimeListManga(ctx context.Context, opts RunOptions, pages int) error {
	urls := myanimelist.MangaRankingURLs(pages)
	s.log.Info(ctx, "Collecting manga from %d ranking pages", len(urls))
	return s.crawl(ctx, opts, urlData(urls))
}

func (s *ScraperService) CollectNewlyAdded(ctx context.Context, opts RunOptions) error {
	return s.crawl(ctx, opts, urlData(myanimelist.NewlyAddedURLs()))
}

func (s *ScraperService) ScrapeMyAnimeList(ctx context.Context, opts RunOptions, sel AnimeSelection) error {
	urls := sel.URLs
	if urls == nil {
		var err error
		urls, err = s.links.AnimeURLs(ctx, sel.OnlyNew, sel.Days)
		if err != nil {
			return err
		}
	}
	if len(sel.Excluded) > 0 {
		excluded := map[string]bool{}
		for _, u := range sel.Excluded {
			excluded[u] = true
		}
		kept := urls[:0:0]
		for _, u := range urls {
			if !excluded[u] {
				kept = append(kept, u)
			}
		}
		urls = kept
	}
	urls, err := s.withoutScraped(ctx, urls)
	if err != nil {
		return err
	}
	return s.crawl(ctx, opts, urlData(urls))
}

func (s *ScraperService) ScrapeMyAnimeListManga(ctx context.Context, opts RunOptions, urls []string) error {
	if len(urls) == 0 {
		// The same strategy as the anime crawl: given nothing, scrape what the
		// catalogue already knows it wants. The anime scrape records the source
		// each anime names as it goes, so the manga worth having accumulate on
		// their own.
		var err error
		urls, err = s.links.MangaURLs(ctx)
		if err != nil {
			return err
		}
		s.log.Info(ctx, "No URLs given, using %d manga links recorded from anime pages", len(urls))
	}
	if len(urls) == 0 {
		s.log.Error(ctx, "No manga URLs given, and none have been recorded yet. Run the anime scrape first so it can collect them, or pass URLs as arguments or with --file.")
		return nil
	}
	urls, err := s.withoutScraped(ctx, urls)
	if err != nil {
		return err
	}
	first := make([]progress.Data, len(urls))
	for i, u := range urls {
		first[i] = progress.Data{"url": u, "type": "manga"}
	}
	return s.crawl(ctx, opts, first)
}

func (s *ScraperService) ScrapeSeasonal(ctx context.Context, opts RunOptions, seasonYear string) error {
	s.log.Info(ctx, "Starting seasonal anime scraping for %s", seasonYear)
	seasonURL, err := myanimelist.SeasonalURL(seasonYear)
	if err != nil {
		return err
	}
	s.log.Info(ctx, "Collecting seasonal anime from: %s", seasonURL)
	// The season page's handler queues each anime on it.
	if err := s.crawl(ctx, opts, []progress.Data{{"url": seasonURL, "seasonYear": seasonYear}}); err != nil {
		return err
	}
	s.log.Info(ctx, "Completed seasonal anime scraping for %s", seasonYear)
	return nil
}

func (s *ScraperService) ScrapeYear(ctx context.Context, opts RunOptions, year int) error {
	s.log.Info(ctx, "Starting yearly anime re-scrape for %d", year)
	urls, err := s.links.AnimeURLsForYear(ctx, year)
	if err != nil {
		return fmt.Errorf("listing anime airing in %d: %w", year, err)
	}
	if len(urls) == 0 {
		s.log.Warn(ctx, "No anime in the catalogue air in %d. Nothing to re-scrape -- run `collect` and `scrape new` first if this is a fresh database.", year)
		return nil
	}
	s.log.Info(ctx, "Re-scraping %d anime airing in %d", len(urls), year)
	// No scrape-record filter here, unlike the other crawls: skipping what
	// was scraped before is the opposite of the point of a refresh.
	if err := s.crawl(ctx, opts, urlData(urls)); err != nil {
		return err
	}
	s.log.Info(ctx, "Completed yearly anime re-scrape for %d", year)
	return nil
}

func (s *ScraperService) ScrapeItems(ctx context.Context, opts RunOptions, specs []ItemSpec) error {
	s.log.Info(ctx, "Re-running %d items", len(specs))
	first := make([]progress.Data, len(specs))
	for i, spec := range specs {
		first[i] = spec.Data
	}
	if err := s.crawl(ctx, opts, first); err != nil {
		return err
	}
	s.log.Info(ctx, "Finished re-running %d items", len(specs))
	return nil
}
