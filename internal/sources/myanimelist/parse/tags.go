package parse

import (
	"regexp"

	"github.com/PuerkitoBio/goquery"

	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// reGenreHref is a MAL genre link: /anime/genre/1/Action, /manga/genre/41/Seinen,
// absolute or relative. Genres, explicit genres, themes and demographics all
// link here and share one numbering per kind.
var reGenreHref = regexp.MustCompile(`/(anime|manga)/genre/(\d+)(?:[/?#]|$)`)

// ReadSourceTags is every genre, explicit genre, theme and demographic in
// the sidebar of an anime or manga page, as MAL source tags: Key
// "anime:<id>" or "manga:<id>" from the link, Name the link text. Never nil;
// a tag linked twice is listed once.
//
// The rows are found by their links rather than their labels: MAL labels
// them "Genre"/"Genres", "Theme"/"Themes" and so on by count.
func ReadSourceTags(doc *goquery.Document) []taxonomy.SourceTag {
	tags := []taxonomy.SourceTag{}
	seen := map[string]bool{}
	doc.Find("#content td .spaceit_pad a").Each(func(_ int, a *goquery.Selection) {
		href, _ := a.Attr("href")
		m := reGenreHref.FindStringSubmatch(href)
		if m == nil {
			return
		}
		key := m[1] + ":" + m[2]
		if seen[key] {
			return
		}
		name := mangaNorm(a.Text())
		// The anime sidebar's text repeats each name ("ActionAction") where a
		// hidden itemprop span sits beside the link; halve it the same way
		// in case MAL ever moves that span inside the anchor.
		if half, ok := firstHalfIfEqual(name); ok && half != "" {
			name = half
		}
		if name == "" {
			title, _ := a.Attr("title")
			name = mangaNorm(title)
		}
		if name == "" {
			return
		}
		seen[key] = true
		tags = append(tags, taxonomy.SourceTag{
			Source: taxonomy.SourceMyAnimeList,
			Key:    key,
			Name:   name,
		})
	})
	return tags
}
