// Package mangaupdates is the MangaUpdates source: a REST client that keeps
// to a conservative request rate, and the mapping of a series to a catalog
// record (publication status, volume/chapter counts, genres).
//
// MangaUpdates is a match-only source: its series carry no MAL or AniList
// ids, so a series is synced only once the crosswalk (the mangadex source,
// which records MangaDex's MangaUpdates link as an external_id row) has tied
// it to one of our works. A series is never matched by title and never
// creates a work.
package mangaupdates

import (
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/httpapi"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
)

// Endpoint is the MangaUpdates API (v1). Public reads need no account.
const Endpoint = "https://api.mangaupdates.com/v1"

// Terms and limits, from https://api.mangaupdates.com/ and its openapi.yaml
// (read 2026-12-13):
//
//   - No numeric rate limit is published. The Acceptable Use Policy asks:
//     "You will use reasonable spacing between requests so as not to
//     overwhelm the MangaUpdates servers, and employ caching mechanisms when
//     accessing data."
//   - "You will credit MangaUpdates when using data provided by this API."
//   - Not to use the data or API to deceive or defraud users, assist or
//     perform an illegal action, create spam, or damage the database.
//   - No warranty: the API "may change at any time".
//   - No auth for reads; responses carry no rate-limit headers.
//
// So the default is one request every two seconds, one at a time, and the
// stored source_record (hash-skipped) is the cache: a sync only refetches
// what it is asked to. 429/403 pause every caller and repeated refusals stop
// the run (see httpapi).
const (
	DefaultPerMinute = 30
	MaxPerMinute     = 60
)

// NewClient builds a client allowed perMinute requests a minute (0 means
// DefaultPerMinute; capped at MaxPerMinute).
func NewClient(perMinute int, log logger.Logger) *httpapi.Client {
	if perMinute <= 0 {
		perMinute = DefaultPerMinute
	}
	if perMinute > MaxPerMinute {
		perMinute = MaxPerMinute
	}
	return httpapi.New("MangaUpdates", Endpoint, perMinute, log)
}
