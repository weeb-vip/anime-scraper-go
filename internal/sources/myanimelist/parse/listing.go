package parse

import (
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// ListingLink is one anime or manga link read off a listing page: the
// anchor's textContent and its raw href. The caller resolves the href
// (myanimelist.Absolute, as the browser's anchor.href did) and drops the
// query string.
type ListingLink struct {
	Name string
	Href string
}

const (
	// rankingLinkSelector is the title anchor of each row of /topanime.php
	// and /topmanga.php.
	rankingLinkSelector = "table > tbody tr.ranking-list td.title h3 a"
	// newlyAddedLinkSelector is the title anchor of each row of the
	// /anime.php search; the first anchor in div.title is the hover target.
	newlyAddedLinkSelector = "table > tbody tr div.title > a:nth-child(2)"
	// seasonalLinkSelector is every title on a season page in the first
	// category tab (TV), the only one the Node scraper read.
	seasonalLinkSelector = ".seasonal-anime-list.js-seasonal-anime-list.js-seasonal-anime-list-key-1 .link-title"
)

func readListingLinks(doc *goquery.Document, sel string) []ListingLink {
	var out []ListingLink
	doc.Find(sel).Each(func(_ int, a *goquery.Selection) {
		href, _ := a.Attr("href")
		// textContent, untrimmed: the Node scraper stored it as it came.
		out = append(out, ListingLink{Name: a.Text(), Href: href})
	})
	return out
}

// ReadRankingLinks reads a ranking page's fifty titles.
func ReadRankingLinks(doc *goquery.Document) []ListingLink {
	return readListingLinks(doc, rankingLinkSelector)
}

// ReadNewlyAddedLinks reads a "just added" search page's titles.
func ReadNewlyAddedLinks(doc *goquery.Document) []ListingLink {
	return readListingLinks(doc, newlyAddedLinkSelector)
}

// ReadSeasonalLinks reads a season page's titles. Unlike the ranking pages
// the name is trimmed, and an empty one is "Unknown".
func ReadSeasonalLinks(doc *goquery.Document) []ListingLink {
	links := readListingLinks(doc, seasonalLinkSelector)
	for i := range links {
		links[i].Name = animeTrim(links[i].Name)
		if links[i].Name == "" {
			links[i].Name = "Unknown"
		}
	}
	return links
}

// animeIsJSSpace is JavaScript's String.prototype.trim whitespace set.
func animeIsJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

// animeTrim is JavaScript's String.prototype.trim.
func animeTrim(s string) string { return strings.TrimFunc(s, animeIsJSSpace) }
