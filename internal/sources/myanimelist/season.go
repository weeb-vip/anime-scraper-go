package myanimelist

import (
	"context"
	"fmt"

	"github.com/weeb-vip/anime-scraper-go/internal/crawler"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist/parse"
)

// seasonCollector records a season page's anime and queues each one for a
// full scrape tagged with the season. The Node scraper's
// collectSeasonalAnime.
type seasonCollector struct {
	d *Deps
}

// NewSeasonCollector is the handler for /anime/season/<year>/<season>. Its
// data carries url and seasonYear ("SUMMER_2025").
func NewSeasonCollector(deps *Deps) crawler.Handler {
	return &seasonCollector{d: deps}
}

func (c *seasonCollector) Handle(ctx context.Context, data progress.Data) error {
	url := data.URL()
	seasonYear, hasSeasonYear := data["seasonYear"]
	c.d.Log.Debug(ctx, "Collecting seasonal anime on page %s", url)

	page, err := c.d.Loader.Load(ctx, url, fetch.Options{})
	if err != nil {
		return err
	}
	c.d.Log.Debug(ctx, "Page %s loaded", url)

	links := parse.ReadSeasonalLinks(page.Doc)
	urls := make([]string, len(links))
	for i, link := range links {
		urls[i] = listingURL(link.Href)
	}

	// Node saved them all with Promise.all before queuing any.
	var first error
	for i, link := range links {
		_, err := c.d.Links.RecordByLink(ctx, linkrepo.UpsertInput{Name: link.Name, Link: urls[i], Type: linkrepo.RecordAnime})
		if err != nil && first == nil {
			first = err
		}
	}
	if first != nil {
		return first
	}

	label := jsString(seasonYear, hasSeasonYear)
	c.d.Log.Info(ctx, "Collected %d seasonal anime for %s", len(links), label)
	c.d.Log.Info(ctx, "Queuing %d anime pages for scraping", len(links))

	for i, link := range links {
		item := progress.Data{
			"url": urls[i],
			// Only for the progress view's label; the anime handler ignores it.
			"title": link.Name,
		}
		// Node queued seasonYear: undefined when it had none, which JSON
		// drops; leaving the key out is the same payload.
		if hasSeasonYear {
			item["seasonYear"] = seasonYear
		}
		c.d.Queue.Queue(ctx, item)
	}
	return nil
}

// jsString is a value as a JavaScript template literal prints it.
func jsString(v any, present bool) string {
	switch {
	case !present:
		return "undefined"
	case v == nil:
		return "null"
	}
	return fmt.Sprint(v)
}
