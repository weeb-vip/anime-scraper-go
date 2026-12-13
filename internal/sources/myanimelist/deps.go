// Package myanimelist scrapes MyAnimeList: its ranking, season and "just
// added" listings, anime and manga pages, cast lists, episodes, characters
// and voice actors. One handler per kind of page; the Router sends each
// queued item to its handler.
package myanimelist

import (
	"context"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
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
	// Catalog merges the columns field precedence decides (titles,
	// synopsis, dates, status, counts, image, source work) instead of the
	// scrape writing them: a column another source owns or an admin locked
	// is left alone. Nil writes every column straight from the page, as
	// before the catalog.
	Catalog CatalogMerge
}

// CatalogMerge is catalog.ScrapeMerge as the handlers use it.
type CatalogMerge interface {
	// MergedColumns are left out of the scrape's own write to an existing
	// row.
	MergedColumns(kind taxonomy.MediaKind) []string
	// Merge records rec as MAL's answer for mediaID and merges vals.
	Merge(ctx context.Context, mediaID string, rec *catalog.Record, vals catalog.Values, isNew bool) (*catalog.Plan, error)
	// SetField merges one field from source into mediaID.
	SetField(ctx context.Context, kind taxonomy.MediaKind, mediaID, source string, f catalog.Field, v any) (*catalog.Plan, error)
}
