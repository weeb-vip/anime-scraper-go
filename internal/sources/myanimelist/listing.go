package myanimelist

import (
	"context"

	"github.com/weeb-vip/anime-scraper-go/internal/crawler"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist/parse"
)

// rankingCollector records one page of a MAL ranking table (/topanime.php or
// /topmanga.php) as links of its record type. The Node scraper's
// collectRankingPage.
type rankingCollector struct {
	d          *Deps
	recordType linkrepo.RecordType
}

// NewRankingCollector is the handler for a ranking page whose rows are
// recordType.
func NewRankingCollector(deps *Deps, recordType linkrepo.RecordType) crawler.Handler {
	return &rankingCollector{d: deps, recordType: recordType}
}

func (c *rankingCollector) Handle(ctx context.Context, data progress.Data) error {
	url := data.URL()
	c.d.Log.Debug(ctx, "Collecting %s on page %s", c.recordType, url)
	// Node did not block scripts on the listing pages.
	page, err := c.d.Loader.Load(ctx, url, fetch.Options{})
	if err != nil {
		return err
	}
	c.d.Log.Debug(ctx, "Page %s loaded", url)
	return recordListingLinks(ctx, c.d, parse.ReadRankingLinks(page.Doc), c.recordType)
}

// newlyAddedCollector records one page of the "just added" anime search.
// The Node scraper's collectNewAnime.
type newlyAddedCollector struct {
	d *Deps
}

// NewNewlyAddedCollector is the handler for an /anime.php search page.
func NewNewlyAddedCollector(deps *Deps) crawler.Handler {
	return &newlyAddedCollector{d: deps}
}

func (c *newlyAddedCollector) Handle(ctx context.Context, data progress.Data) error {
	url := data.URL()
	c.d.Log.Debug(ctx, "Collecting anime on page %s", url)
	page, err := c.d.Loader.Load(ctx, url, fetch.Options{})
	if err != nil {
		return err
	}
	c.d.Log.Debug(ctx, "Page %s loaded", url)
	return recordListingLinks(ctx, c.d, parse.ReadNewlyAddedLinks(page.Doc), linkrepo.RecordAnime)
}

// listingURL is the browser's anchor.href with the query string dropped.
func listingURL(href string) string {
	return StripQuery(Absolute(href))
}

// recordListingLinks upserts every link. Node wrote them all at once with
// Promise.all, so one failing write did not stop the others but did fail
// the page; likewise here: every link is tried and the first error returned.
func recordListingLinks(ctx context.Context, d *Deps, links []parse.ListingLink, recordType linkrepo.RecordType) error {
	var first error
	for _, link := range links {
		_, err := d.Links.RecordByLink(ctx, linkrepo.UpsertInput{
			Name: link.Name,
			Link: listingURL(link.Href),
			Type: recordType,
		})
		if err != nil && first == nil {
			first = err
		}
	}
	return first
}
