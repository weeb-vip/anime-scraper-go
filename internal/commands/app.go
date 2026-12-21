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
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/field_precedence"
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
	"github.com/weeb-vip/anime-scraper-go/internal/services/fieldprecedence"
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

	svc := servicesOn(database)
	animeService, workService, links, tags := svc.anime, svc.works, svc.links, svc.tags
	catalogData := svc.catalogData

	records := scrape_record.NewScrapeRecordService(cfg.AppConfig.ScrapeRecordFile)
	media := svc.catalogRepos().Media
	// One transaction (one commit) per title's catalog write, over the same
	// services built on the transaction.
	catalogTx := catalog.TxOn(database, func(tx *db.DB) catalog.Repos { return servicesOn(tx).catalogRepos() })
	// Field precedence from field_precedence (admin-edited), read on first
	// merge and every catalog.PrecedenceTTL after; both merges share it.
	precedence := catalog.NewPrecedenceCache(
		fieldprecedence.NewFieldPrecedenceService(field_precedence.NewFieldPrecedenceRepository(database)),
		log.Named("FieldPrecedence"))
	pipeline := catalog.NewPipeline(catalogData, media, tags, log.Named("CatalogSync"))
	pipeline.Tx = catalogTx
	pipeline.Merger.Precedence = precedence
	scrapeMerge := catalog.NewScrapeMerge(catalogData, media, log.Named("CatalogMerge"))
	scrapeMerge.Tx = catalogTx
	scrapeMerge.Merger.Precedence = precedence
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
	runs.Fetch = cfg.FetchConfig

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

// services are the data services over one database handle: the pool, or
// a transaction's.
type services struct {
	anime       anime.AnimeServiceImpl
	works       work.WorkServiceImpl
	links       links.LinkServiceImpl
	catalogData catalogdata.CatalogDataServiceImpl
	tags        taxonomysvc.TaxonomyServiceImpl
}

func servicesOn(d *db.DB) services {
	linkRepo := linkrepo.NewMyanimelistLinkRepository(d)
	externalIDs := external_id.NewExternalIDRepository(d)
	return services{
		anime: anime.NewAnimeService(
			animerepo.NewAnimeRepository(d),
			anime_episode.NewAnimeEpisodeRepository(d),
			anime_character.NewAnimeCharacterRepository(d),
			anime_staff.NewAnimeStaffRepository(d),
			anime_character_staff_link.NewAnimeCharacterStaffLinkRepository(d),
			anime_season.NewAnimeSeasonRepository(d),
			linkRepo,
			anime_character_anime_link.NewAnimeCharacterAnimeLinkRepository(d),
			externalIDs,
			// On a transaction's handle this nests as a savepoint.
			anime.TxOn(d),
		),
		works: work.NewWorkService(
			workrepo.NewWorkRepository(d),
			work_character_link.NewWorkCharacterLinkRepository(d),
			linkRepo,
			externalIDs,
		),
		links: links.NewLinkService(linkRepo),
		catalogData: catalogdata.NewCatalogDataService(
			externalIDs,
			source_record.NewSourceRecordRepository(d),
			field_provenance.NewFieldProvenanceRepository(d),
		),
		tags: taxonomysvc.NewTaxonomyService(taxonomysvc.NewStore(d)),
	}
}

// catalogRepos are the catalog's view of s.
func (s services) catalogRepos() catalog.Repos {
	return catalog.Repos{
		Data:   s.catalogData,
		Media:  &catalog.ServiceMedia{Anime: s.anime, Works: s.works, Links: s.links},
		Tagger: s.tags,
	}
}

func (a *app) Close() {
	if a.db != nil {
		_ = a.db.Close()
	}
}
