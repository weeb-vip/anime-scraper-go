package commands

import (
	"context"
	"os"

	"github.com/weeb-vip/anime-scraper-go/config"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
	animerepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character_anime_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character_staff_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_episode"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_season"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_staff"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	workrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work_character_link"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/scraper"
	"github.com/weeb-vip/anime-scraper-go/internal/services/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/services/deduplicate"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
	"github.com/weeb-vip/anime-scraper-go/internal/services/scrape_record"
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
	// tags is the tag taxonomy. Nil until the taxonomy service is wired in
	// newApp (it should also go into scraper.Services.Tags); backfill-tags
	// refuses to write without it.
	tags taxonomy.Tagger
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

	links := links.NewLinkService(linkrepo.NewMyanimelistLinkRepository(database))
	animeService := anime.NewAnimeService(
		animerepo.NewAnimeRepository(database),
		anime_episode.NewAnimeEpisodeRepository(database),
		anime_character.NewAnimeCharacterRepository(database),
		anime_staff.NewAnimeStaffRepository(database),
		anime_character_staff_link.NewAnimeCharacterStaffLinkRepository(database),
		anime_season.NewAnimeSeasonRepository(database),
		linkrepo.NewMyanimelistLinkRepository(database),
		anime_character_anime_link.NewAnimeCharacterAnimeLinkRepository(database),
	)
	workService := work.NewWorkService(
		workrepo.NewWorkRepository(database),
		work_character_link.NewWorkCharacterLinkRepository(database),
	)
	records := scrape_record.NewScrapeRecordService(cfg.AppConfig.ScrapeRecordFile)

	runs := scraper.NewRunFactory(cfg.ProgressConfig, scraper.Services{
		Anime:   animeService,
		Works:   workService,
		Links:   links,
		Records: records,
	}, scraper.NewFetcherFactory(*cfg), log)

	return &app{
		cfg:     *cfg,
		log:     log,
		db:      database,
		anime:   animeService,
		scraper: scraper.NewScraperService(runs, links, records, log),
		dedupe:  deduplicate.NewDeduplicateService(animeService, log),
	}, nil
}

func (a *app) Close() {
	if a.db != nil {
		_ = a.db.Close()
	}
}
