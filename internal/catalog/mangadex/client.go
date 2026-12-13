// Package mangadex is the MangaDex source, used as the crosswalk to
// MangaUpdates and for MangaDex's tags. MangaDex manga carry links to other
// sites (attributes.links: "mal", "al", "mu", ...); a manga whose MAL link is
// one of our works is matched to it, and its MangaUpdates link is recorded
// as that work's mangaupdates external_id, which the mangaupdates source then
// syncs. MangaDex never wins a merged field (it is in no list in
// precedence.go) and never creates a work: it is match-only.
package mangadex

import (
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/httpapi"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
)

// Endpoint is the MangaDex API. Public reads need no auth.
const Endpoint = "https://api.mangadex.org"

// Terms and limits, from https://api.mangadex.org/docs/ (the Acceptable
// Usage Policy) and docs/2-limitations (read 2026-12-13 via the
// api.mangadex.dev mirror; api.mangadex.org was down for maintenance):
//
//   - "A global limit of approximately 5 requests per second per IP
//     address"; over it, 429 for every *.mangadex.org request, with
//     X-RateLimit-Limit, X-RateLimit-Remaining and X-RateLimit-Retry-After
//     (a unix time). Keeping on through 429s earns "a temporary IP address
//     ban, resulting in a generic HTTP 403", then no answers at all.
//   - "The request MUST have a User-Agent header, and it must not be
//     spoofed."
//   - "Requests where offset + size > 10.000 will be rejected"; size (limit)
//     is at most 100.
//   - AUP: "You MUST credit MangaDex"; "You CANNOT run ads or paid services
//     on your website and/or apps" ("you must not be profiting from our
//     API"; donations are fine; exceptions "may be made for legitimate
//     services").
//
// So the default is one request a second (a fifth of the guaranteed rate),
// one at a time; a 429 or 403 pauses every caller and repeated refusals stop
// the run before a ban (see httpapi). A crosswalk walk reads 100 manga per
// request.
const (
	DefaultPerMinute = 60
	MaxPerMinute     = 120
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
	return httpapi.New("MangaDex", Endpoint, perMinute, log)
}
