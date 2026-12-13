package commands

import (
	"context"
	"os"

	"github.com/weeb-vip/anime-scraper-go/config"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
	animerepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character_anime_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character_staff_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_episode"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_season"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_staff"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/field_provenance"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/source_record"
	workrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work_character_link"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/scraper"
	"github.com/weeb-vip/anime-scraper-go/internal/services/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/services/catalogdata"
	"github.com/weeb-vip/anime-scraper-go/internal/services/deduplicate"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
	"github.com/weeb-vip/anime-scraper-go/internal/services/scrape_record"
	taxonomysvc "github.com/weeb-vip/anime-scraper-go/internal/services/taxonomy"
	"github.com/weeb-vip/anime-scraper-go/internal/services/work"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// app is the DI root: database → repositories → services → scraper.
type app struct {
	cfg     config.Config
	log     logger.Logger
	db      *db.DB
	anime   anime.AnimeServiceImpl
	scraper scraper.ScraperServiceImpl
	dedupe  deduplicate.DeduplicateServiceImpl
	// catalog is the multi-source sync pipeline (sync commands).
	catalog *catalog.Pipeline
	// tags is the tag taxonomy (scrapes and backfill-tags write through it).
	tags taxonomy.Tagger
	// taxonomy is the same service as tags, for the taxonomy commands.
	taxonomy taxonomysvc.TaxonomyServiceImpl
}

// newAppHook lets tests swap the wiring.
var newAppHook func(ctx context.Context) (*app, error)

func newApp(ctx context.Context) (*app, error) {
	if newAppHook != nil {
		return newAppHook(ctx)
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		return nil, err
	}
	log := logger.New(logger.ParseLevel(cfg.AppConfig.LogLevel), os.Stdout)

	database, err := db.NewDatabase(cfg.DBConfig)
	if err != nil {
		return nil, err
	}

	linkRepo := linkrepo.NewMyanimelistLinkRepository(database)
	externalIDs := external_id.NewExternalIDRepository(database)
	links := links.NewLinkService(linkRepo)
	animeService := anime.NewAnimeService(
		animerepo.NewAnimeRepository(database),
		anime_episode.NewAnimeEpisodeRepository(database),
		anime_character.NewAnimeCharacterRepository(database),
		anime_staff.NewAnimeStaffRepository(database),
		anime_character_staff_link.NewAnimeCharacterStaffLinkRepository(database),
		anime_season.NewAnimeSeasonRepository(database),
		linkRepo,
		anime_character_anime_link.NewAnimeCharacterAnimeLinkRepository(database),
		externalIDs,
		anime.TxOn(database),
	)
	workService := work.NewWorkService(
		workrepo.NewWorkRepository(database),
		work_character_link.NewWorkCharacterLinkRepository(database),
		linkRepo,
		externalIDs,
	)
	catalogData := catalogdata.NewCatalogDataService(
		externalIDs,
		source_record.NewSourceRecordRepository(database),
		field_provenance.NewFieldProvenanceRepository(database),
	)

	records := scrape_record.NewScrapeRecordService(cfg.AppConfig.ScrapeRecordFile)
	tags := taxonomysvc.NewTaxonomyService(taxonomysvc.NewStore(database))
	media := &catalog.ServiceMedia{Anime: animeService, Works: workService, Links: links}
	// One transaction (one commit) per title's catalog write.
	catalogTx := catalog.TxOn(database)
	pipeline := catalog.NewPipeline(catalogData, media, tags, log.Named("CatalogSync"))
	pipeline.Tx = catalogTx
	scrapeMerge := catalog.NewScrapeMerge(catalogData, media, log.Named("CatalogMerge"))
	scrapeMerge.Tx = catalogTx
	seedLog := log.Named("TaxonomyService")

	runs := scraper.NewRunFactory(cfg.ProgressConfig, scraper.Services{
		Anime:   animeService,
		Works:   workService,
		Links:   links,
		Records: records,
		Tags:    tags,
		// MAL scrapes merge the catalog's columns by precedence.
		Catalog: scrapeMerge,
		SeedTags: func(ctx context.Context) error {
			res, err := tags.LoadSeed(ctx)
			if err == nil {
				seedLog.Debug(ctx, "Tag seed: %s", res)
			}
			return err
		},
	}, scraper.NewFetcherFactory(*cfg), log)

	return &app{
		cfg:      *cfg,
		log:      log,
		db:       database,
		anime:    animeService,
		scraper:  scraper.NewScraperService(runs, links, records, log),
		dedupe:   deduplicate.NewDeduplicateService(animeService, log),
		tags:     tags,
		taxonomy: tags,
		catalog:  pipeline,
	}, nil
}

func (a *app) Close() {
	if a.db != nil {
		_ = a.db.Close()
	}
}
