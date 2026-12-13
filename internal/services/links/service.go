// Package links is the business logic over myanimelist_link: recording MAL
// URLs as they are found, and resolving them to our records.
package links

import (
	"context"

	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
)

type LinkServiceImpl interface {
	Record(ctx context.Context, in linkrepo.UpsertInput) (*linkrepo.MyanimelistLink, error)
	// RecordByLink is Record matched on the URL alone, never on name+type
	// (which rewrites another title's link when two share a name).
	RecordByLink(ctx context.Context, in linkrepo.UpsertInput) (*linkrepo.MyanimelistLink, error)
	Resolve(ctx context.Context, link string) (*linkrepo.Resolved, error)
	// MalIDTargets is the rows the recorded anime, manga or staff links for
	// a MAL id name, oldest link first; take the first that exists.
	MalIDTargets(ctx context.Context, t linkrepo.RecordType, malID int) ([]linkrepo.Resolved, error)
	// LiveMalIDTarget is linkrepo.FirstLive: the oldest link for the MAL id
	// whose row exists, or "".
	LiveMalIDTarget(ctx context.Context, t linkrepo.RecordType, malID int, alive linkrepo.Alive) (string, error)
	// AnimeURLs is every anime link, or with onlyNew the ones created in the
	// last `days` days.
	AnimeURLs(ctx context.Context, onlyNew bool, days int) ([]string, error)
	MangaURLs(ctx context.Context) ([]string, error)
	AnimeURLsForYear(ctx context.Context, year int) ([]string, error)
}
