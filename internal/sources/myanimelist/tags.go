package myanimelist

import (
	"context"

	"github.com/PuerkitoBio/goquery"

	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist/parse"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// recordTags hands the page's genres, themes and demographics to the
// taxonomy as what MAL says about the title. An empty list is sent too: it
// clears tags MAL has since removed. Skipped when no Tagger is wired. Like
// the other side writes, a failure is a warning, not a failed item.
func recordTags(ctx context.Context, d *Deps, doc *goquery.Document, kind taxonomy.MediaKind, id string) {
	if d.Tags == nil || id == "" {
		return
	}
	tags := parse.ReadSourceTags(doc)
	if err := d.Tags.SetSourceTags(ctx, kind, id, taxonomy.SourceMyAnimeList, tags); err != nil {
		d.Log.Warn(ctx, "Could not record MyAnimeList tags for %s %s: %s", kind, id, err)
		return
	}
	d.Log.Debug(ctx, "Recorded %d MyAnimeList tags for %s %s", len(tags), kind, id)
}
