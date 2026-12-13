package parse

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// The characters tab of a MAL manga page: /manga/<id>/<slug>/characters.
//
// The same list as an anime's /characters tab minus the voice actors. Each
// character is its own table.js-manga-character-table. The MAL character id
// in the href is the only identity worth keying on: it is what makes Alucard
// in the Hellsing manga and in Hellsing Ultimate the same row.

// RawMangaCharacter is one table as read. "" is the Node scraper's null.
type RawMangaCharacter struct {
	Name  string
	Href  string
	Image string
	Role  string
}

// MangaCharacter is a character that can be keyed.
type MangaCharacter struct {
	MalCharacterID int
	Name           string
	// URL is the href without its query string.
	URL string
	// Image is "" when there is none.
	Image string
	// Role is "Unknown" when MAL gives none.
	Role string
}

// ReadMangaCharacters reads every character table on the page.
func ReadMangaCharacters(doc *goquery.Document) []RawMangaCharacter {
	out := []RawMangaCharacter{}
	doc.Find("table.js-manga-character-table").Each(func(_ int, table *goquery.Selection) {
		h3 := table.Find("h3.h3_character_name").First()
		// The name's own anchor, else any character link in the table.
		anchor := h3.Closest("a")
		if anchor.Length() == 0 {
			anchor = table.Find(`a[href*="/character/"]`).First()
		}
		href, _ := anchor.Attr("href")

		// lazyload: the real URL is in data-src, src is a placeholder.
		img := table.Find("img").First()
		image, _ := img.Attr("data-src")
		if image == "" {
			image, _ = img.Attr("src")
		}

		name := ""
		if h3.Length() > 0 {
			name = mangaNorm(h3.Text())
		}
		out = append(out, RawMangaCharacter{
			Name:  name,
			Href:  href,
			Image: image,
			Role:  mangaNorm(FindText(table, ".spaceit_pad small")),
		})
	})
	return out
}

var reMangaCharacterID = regexp.MustCompile(`/character/(\d+)`)

// MalCharacterIDFromURL reads 601 from .../character/601/Alucard; 0 when the
// URL is not a character's.
func MalCharacterIDFromURL(u string) int {
	m := reMangaCharacterID.FindStringSubmatch(u)
	if m == nil {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	return n
}

// ToMangaCharacters drops what cannot be keyed -- a row with no character id
// or no name -- since writing it by name would recreate the per-title
// duplicates the id prevents. A repeated id keeps the first.
func ToMangaCharacters(raw []RawMangaCharacter) []MangaCharacter {
	seen := map[int]bool{}
	out := []MangaCharacter{}
	for _, row := range raw {
		id := MalCharacterIDFromURL(row.Href)
		if id == 0 || row.Name == "" || seen[id] {
			continue
		}
		seen[id] = true
		role := row.Role
		if role == "" {
			role = "Unknown"
		}
		out = append(out, MangaCharacter{
			MalCharacterID: id,
			Name:           row.Name,
			URL:            strings.SplitN(row.Href, "?", 2)[0],
			Image:          row.Image,
			Role:           role,
		})
	}
	return out
}
