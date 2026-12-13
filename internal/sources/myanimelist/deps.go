// Package myanimelist scrapes MyAnimeList: its ranking, season and "just
// added" listings, anime and manga pages, cast lists, episodes, characters
// and voice actors. One handler per kind of page; the Router sends each
// queued item to its handler.
package myanimelist

import (
	"github.com/weeb-vip/anime-scraper-go/internal/crawler"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/services/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
	"github.com/weeb-vip/anime-scraper-go/internal/services/scrape_record"
	"github.com/weeb-vip/anime-scraper-go/internal/services/work"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// BaseURL is MAL's origin.
const BaseURL = "https://myanimelist.net"

// Deps is what the handlers need. Every field is an interface, so a handler
// can be tested with fakes.
type Deps struct {
	Loader  PageLoader
	Queue   crawler.Queuer
	Anime   anime.AnimeServiceImpl
	Works   work.WorkServiceImpl
	Links   links.LinkServiceImpl
	Records scrape_record.ScrapeRecordServiceImpl
	Log     logger.Logger
	// DataTypes says which follow-up crawls an anime or manga page queues.
	DataTypes DataTypes
	// Tags records the genres, themes and demographics a page lists. Nil
	// skips tagging (the taxonomy is not wired yet, or a test).
	Tags taxonomy.Tagger
}
