package parse

import (
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// The source relation on a MAL anime page.
//
// MAL states the source twice and the two disagree in a way that matters. The
// sidebar says what kind of thing was adapted -- "Manga", "Light novel" -- and
// Related Entries lists the actual entries, which for a light novel series
// routinely includes both an Adaptation (Manga) and an Adaptation (Light
// Novel). That is Spice & Wolf: the anime adapts the novel, and the manga is
// itself an adaptation of it. The sidebar's Source chooses between them.

// AdaptationEntry is one related entry.
type AdaptationEntry struct {
	Relation string
	// Kind is the parenthetical: "Light Novel" in "Adaptation (Light Novel)".
	// On a manga page it is the anime's media type instead ("TV", "OVA").
	Kind  string
	Href  string
	Title string
	// RecordType is which side of MAL the entry points at: anime or manga.
	RecordType string
}

var (
	reWhitespace = regexp.MustCompile(`\s+`)
	reMangaHref  = regexp.MustCompile(`/manga/\d+`)
	reAnimeHref  = regexp.MustCompile(`/anime/\d+`)
	reParen      = regexp.MustCompile(`\(([^)]+)\)`)
	reNonLetter  = regexp.MustCompile(`[^a-z]`)
	reAdaptation = regexp.MustCompile(`(?i)adaptation`)
)

// Norm collapses whitespace and trims.
func Norm(s string) string {
	return strings.TrimSpace(reWhitespace.ReplaceAllString(s, " "))
}

// ReadAdaptations reads Related Entries in both of MAL's layouts.
func ReadAdaptations(doc *goquery.Document) []AdaptationEntry {
	var found []AdaptationEntry
	push := func(relation, href, title string) {
		if href == "" {
			return
		}
		isManga := reMangaHref.MatchString(href)
		isAnime := reAnimeHref.MatchString(href)
		if !isManga && !isAnime {
			return
		}
		kind := ""
		if m := reParen.FindStringSubmatch(relation); m != nil {
			kind = m[1]
		}
		recordType := "anime"
		if isManga {
			recordType = "manga"
		}
		found = append(found, AdaptationEntry{Relation: relation, Kind: kind, Href: href, Title: title, RecordType: recordType})
	}

	// The tile layout, which is what MAL serves today.
	doc.Find(".related-entries .entry").Each(func(_ int, entry *goquery.Selection) {
		anchor := entry.Find(".title a").First()
		// Some .entry nodes carry no link at all; skipping them is not an error.
		if anchor.Length() == 0 {
			return
		}
		href, _ := anchor.Attr("href")
		push(Norm(entry.Find(".relation").First().Text()), href, Norm(anchor.Text()))
	})

	// The table layout, which still appears inside .related-entries for some
	// relation kinds and standalone on older entries.
	doc.Find(".related-entries table tr, table.anime_detail_related_anime tr").Each(func(_ int, row *goquery.Selection) {
		label := strings.TrimSuffix(Norm(row.Find("td.ar, td:first-child").First().Text()), ":")
		row.Find("td a").Each(func(_ int, anchor *goquery.Selection) {
			href, _ := anchor.Attr("href")
			push(label, href, Norm(anchor.Text()))
		})
	})
	return found
}

// fold lowercases and keeps letters only: "Light novel" == "(Light Novel)".
func fold(s string) string {
	return reNonLetter.ReplaceAllString(strings.ToLower(s), "")
}

func uniqueByHref(entries []AdaptationEntry) []AdaptationEntry {
	seen := map[string]bool{}
	var out []AdaptationEntry
	for _, e := range entries {
		if seen[e.Href] {
			continue
		}
		seen[e.Href] = true
		out = append(out, e)
	}
	return out
}

// PickSourceAdaptation picks the manga entry an anime is adapted from, or nil
// rather than guessing when several adaptations and no Source decide it. A
// null source_work_id is fixed by the next scrape; a wrong one never is.
func PickSourceAdaptation(entries []AdaptationEntry, source string) *AdaptationEntry {
	var adaptations []AdaptationEntry
	for _, e := range entries {
		if e.RecordType == "manga" && reAdaptation.MatchString(e.Relation) {
			adaptations = append(adaptations, e)
		}
	}
	// MAL lists the same entry in both layouts.
	unique := uniqueByHref(adaptations)
	if len(unique) == 0 {
		return nil
	}
	if source != "" {
		for i := range unique {
			if unique[i].Kind != "" && fold(unique[i].Kind) == fold(source) {
				return &unique[i]
			}
		}
	}
	if len(unique) == 1 {
		return &unique[0]
	}
	return nil
}

// PickAnimeAdaptations is every anime a manga page relates to by adaptation.
// Candidates only: SourceMatchesWorkType decides which become links.
func PickAnimeAdaptations(entries []AdaptationEntry) []AdaptationEntry {
	var adaptations []AdaptationEntry
	for _, e := range entries {
		if e.RecordType == "anime" && reAdaptation.MatchString(e.Relation) {
			adaptations = append(adaptations, e)
		}
	}
	return uniqueByHref(adaptations)
}

// family folds MAL's spellings into the kind of source they describe. Order
// matters: light and web novels contain "novel" and must be caught first.
func family(value string) string {
	f := fold(value)
	switch {
	case strings.Contains(f, "lightnovel"):
		return "lightnovel"
	case strings.Contains(f, "webnovel"):
		return "webnovel"
	case strings.Contains(f, "visualnovel"):
		return "visualnovel"
	case strings.Contains(f, "novel") || f == "book":
		return "novel"
	case strings.Contains(f, "manga") || f == "manhwa" || f == "manhua" || f == "oel" || f == "oneshot" || f == "doujinshi":
		return "manga"
	}
	return f
}

// SourceMatchesWorkType says whether an anime's Source is consistent with a
// work's Type. False when either is missing: an unverified link is worse than
// none.
func SourceMatchesWorkType(animeSource, workType string) bool {
	if animeSource == "" || workType == "" {
		return false
	}
	return family(animeSource) == family(workType)
}
