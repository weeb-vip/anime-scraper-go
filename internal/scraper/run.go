// Package scraper runs the scrape commands: it builds a run (browser or HTTP
// fetcher, crawler, progress tracker), queues the first pages, waits for the
// run to finish and reports it.
package scraper

import (
	"context"
	"fmt"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
	"os"
	"strings"
	"time"

	"github.com/weeb-vip/anime-scraper-go/config"
	"github.com/weeb-vip/anime-scraper-go/internal/crawler"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/services/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
	"github.com/weeb-vip/anime-scraper-go/internal/services/scrape_record"
	"github.com/weeb-vip/anime-scraper-go/internal/services/work"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist"
)

// RunOptions are the flags every crawl shares.
type RunOptions struct {
	// Concurrency is how many pages load at once (the Node --limit).
	Concurrency int
	Headless    bool
	// DataTypes limits the follow-up crawls; empty means all.
	DataTypes []string
}

// Services are the long-lived dependencies a run's handlers use.
type Services struct {
	Anime   anime.AnimeServiceImpl
	Works   work.WorkServiceImpl
	Links   links.LinkServiceImpl
	Records scrape_record.ScrapeRecordServiceImpl
	// Catalog merges the columns the multi-source catalog decides; nil
	// writes them straight from the scrape (the pre-catalog behaviour).
	Catalog myanimelist.CatalogMerge
	// Tags normalises source tags; nil skips tagging.
	Tags taxonomy.Tagger
	// SeedTags loads tags.yaml entries the database lacks at the start of
	// each run (insert-only, cheap); nil skips it. A failure is logged and
	// the run goes ahead.
	SeedTags func(ctx context.Context) error
}

// FetcherFactory builds the page fetcher for a run.
type FetcherFactory func(opts RunOptions) (fetch.Fetcher, error)

// NewFetcherFactory picks the fetcher from config: auto (the default: a
// plain GET for server-rendered pages, a browser started only for pages that
// need one), a headless browser for every page, or plain HTTP for every page.
func NewFetcherFactory(cfg config.Config) FetcherFactory {
	return func(opts RunOptions) (fetch.Fetcher, error) {
		newBrowser := func() (fetch.Fetcher, error) {
			return fetch.NewBrowserFetcher(fetch.BrowserOptions{
				ExecutablePath: cfg.BrowserConfig.ExecutablePath,
				Headless:       opts.Headless,
				Pages:          opts.Concurrency,
			})
		}
		var f fetch.Fetcher
		switch strings.ToLower(cfg.FetchConfig.Mode) {
		case "", "auto":
			f = fetch.NewAutoFetcher(fetch.NewHTTPFetcher(cfg.FetchConfig.UserAgent), newBrowser)
		case "http":
			f = fetch.NewHTTPFetcher(cfg.FetchConfig.UserAgent)
		case "browser":
			bf, err := newBrowser()
			if err != nil {
				return nil, err
			}
			f = bf
		default:
			return nil, fmt.Errorf("unknown FETCH_MODE %q (want auto, browser or http)", cfg.FetchConfig.Mode)
		}
		return fetch.NewRateLimited(f, cfg.FetchConfig.RequestsPerSecond), nil
	}
}

// Run is one crawl: its fetcher, crawler, tracker and progress sink.
type Run struct {
	// tags is the Tagger this run's handlers use (nil: tagging off).
	tags    taxonomy.Tagger
	crawler *crawler.Crawler
	tracker *progress.Tracker
	sink    progress.Sink
	fetcher fetch.Fetcher
	log     logger.Logger
}

// RunFactory starts runs.
type RunFactory struct {
	cfg      config.ProgressConfig
	services Services
	fetchers FetcherFactory
	log      logger.Logger
	// Command is what run.started reports; defaults to the process args.
	Command string
	// Fetch is how a run treats a site that refuses it (WaitOutBlocks,
	// MaxPauseMinutes); the zero value keeps the loader's defaults.
	Fetch config.FetchConfig
	// NewSink overrides where progress events go (tests); nil means NATS
	// from config, or nowhere when it is not configured.
	NewSink func() progress.Sink
}

func NewRunFactory(cfg config.ProgressConfig, services Services, fetchers FetcherFactory, log logger.Logger) *RunFactory {
	return &RunFactory{
		cfg:      cfg,
		services: services,
		fetchers: fetchers,
		log:      log,
		Command:  strings.Join(os.Args[1:], " "),
	}
}

// Start launches the browser (or HTTP client), the progress feed and the
// workers.
func (f *RunFactory) Start(ctx context.Context, opts RunOptions) (*Run, error) {
	if opts.Concurrency < 1 {
		opts.Concurrency = 1
	}
	tags := f.services.Tags
	if f.services.SeedTags != nil {
		if err := f.services.SeedTags(ctx); err != nil {
			// Most likely the taxonomy tables are not migrated yet. Tagging
			// would then fail on every page, and its warning would mark every
			// item partial: switch it off for this run instead.
			f.log.Error(ctx, "Loading the tag seed failed, so this run records no tags: %v", err)
			tags = nil
		}
	}
	fetcher, err := f.fetchers(opts)
	if err != nil {
		return nil, err
	}

	var sink progress.Sink
	if f.NewSink != nil {
		sink = f.NewSink()
	} else {
		sink = progress.NewSink(f.cfg.NatsURL, f.cfg.Run, f.cfg.SubjectPrefix, logger.SinkLog(f.log))
	}
	runName := f.cfg.Run
	if runName == "" {
		runName = "local"
	}
	tracker := progress.NewTracker(runName, sink, crawler.DefaultRetryLimit+1, logger.TrackerLog(f.log), nil)

	loader := myanimelist.NewLoader(fetcher, f.log.Named("MyAnimeListService"))
	if f.Fetch.WaitOutBlocks {
		loader.MaxBlocked = 0
	}
	if f.Fetch.MaxPauseMinutes > 0 {
		loader.MaxPause = time.Duration(f.Fetch.MaxPauseMinutes) * time.Minute
	}
	deps := &myanimelist.Deps{
		Loader:    loader,
		Anime:     f.services.Anime,
		Works:     f.services.Works,
		Links:     f.services.Links,
		Records:   f.services.Records,
		Catalog:   f.services.Catalog,
		Tags:      tags,
		Log:       f.log.Named("MyAnimeListService"),
		DataTypes: myanimelist.NewDataTypes(opts.DataTypes),
	}
	c := crawler.New(myanimelist.NewRouter(deps), tracker, crawler.Options{
		Concurrency: opts.Concurrency,
		RetryLimit:  crawler.DefaultRetryLimit,
		Timeout:     crawler.DefaultTimeout,
		Gate:        loader.WaitForPause,
	})
	// The handlers queue their follow-ups through the crawler they run in.
	deps.Queue = c

	tracker.RunStarted(f.Command, opts.Concurrency)
	c.Start(ctx)
	return &Run{crawler: c, tracker: tracker, sink: sink, fetcher: fetcher, log: f.log, tags: tags}, nil
}

// Queue adds one of the run's first pages.
func (r *Run) Queue(ctx context.Context, data progress.Data) { r.crawler.Queue(ctx, data) }

// QueueURL adds a page by URL.
func (r *Run) QueueURL(ctx context.Context, u string) { r.crawler.Queue(ctx, progress.URLData(u)) }

// Wait blocks until every queued page, and everything they queued, is done,
// or the run stopped early; then it returns the error that stopped it.
func (r *Run) Wait() error {
	r.crawler.Idle()
	return r.crawler.Err()
}

// Close reports the run's summary, sends any progress events still buffered,
// and closes the browser.
func (r *Run) Close() {
	r.crawler.Close()
	counts := r.tracker.Counts()
	msg := fmt.Sprintf("run finished: %d items, %d done, %d partial, %d failed", counts.Known, counts.OK, counts.Partial, counts.Failed)
	if d := r.tracker.DedupedCount(); d > 0 {
		msg += fmt.Sprintf(", %d repeat voice actors skipped", d)
	}
	r.log.Info(context.Background(), "%s", msg)
	r.tracker.RunSummary()
	r.sink.Flush()
	if err := r.fetcher.Close(); err != nil {
		r.log.Warn(context.Background(), "closing the browser: %v", err)
	}
}

// Counts is the run's tally.
func (r *Run) Counts() progress.Counts { return r.tracker.Counts() }
