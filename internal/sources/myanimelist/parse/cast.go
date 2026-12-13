package parse

import (
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// CastCharacter is one character table on an anime's "Characters & Staff"
// tab. Empty strings stand for the Node scraper's nulls.
type CastCharacter struct {
	Name string
	Role string
	// Image is the thumbnail's data-src.
	Image string
	// Href is the character link as written in the page; resolve it against
	// the site before use (the Node scraper read anchor.href).
	Href        string
	VoiceActors []CastVoiceActor
}

// CastVoiceActor is one voice actor row under a character.
type CastVoiceActor struct {
	// Name is MAL's "Family, Given".
	Name     string
	Language string
	Href     string
	Image    string
}

const castTableSelector = ".anime-character-container.js-anime-character-container table.js-anime-character-table"

// ReadCast reads every character table, as scrapeCharactersAndStaff's
// page.evaluate did. Selectors are the Node ones: the role is the fourth div
// of its cell and the character link sits in the third.
func ReadCast(doc *goquery.Document) []CastCharacter {
	var out []CastCharacter
	doc.Find(castTableSelector).Each(func(_ int, table *goquery.Selection) {
		var vas []CastVoiceActor
		table.Find(".js-anime-character-va-lang").Each(func(_ int, row *goquery.Selection) {
			vas = append(vas, CastVoiceActor{
				Name:     castTrim(FindText(row, ".spaceit_pad a")),
				Language: castTrim(FindText(row, ".spaceit_pad:nth-of-type(2)")),
				Href:     FindAttr(row, ".spaceit_pad a", "href"),
				Image:    FindAttr(row, "img", "data-src"),
			})
		})
		out = append(out, CastCharacter{
			Name:        castTrim(FindText(table, "h3.h3_character_name")),
			Role:        castTrim(FindText(table, ".spaceit_pad:nth-of-type(4)")),
			Image:       FindAttr(table, "td:nth-child(1) img", "data-src"),
			Href:        FindAttr(table, ".spaceit_pad:nth-of-type(3) a", "href"),
			VoiceActors: vas,
		})
	})
	return out
}

// SplitStaffName turns a cast list's "Family, Given" into the names the
// staff row is keyed on, with the Node scraper's fallbacks: a missing name is
// "Unknown Unknown" (which has no comma, so it all lands in the family name)
// and an empty part is "Unknown". Only the first two comma-separated parts
// count.
func SplitStaffName(name string) (family, given string) {
	if name == "" {
		name = "Unknown Unknown"
	}
	parts := strings.Split(name, ",")
	family = castTrim(parts[0])
	if len(parts) > 1 {
		given = castTrim(parts[1])
	}
	if family == "" {
		family = "Unknown"
	}
	if given == "" {
		given = "Unknown"
	}
	return family, given
}

// castIsJSSpace is the whitespace JavaScript's trim() and \s know.
func castIsJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

// castTrim is String.prototype.trim.
func castTrim(s string) string { return strings.TrimFunc(s, castIsJSSpace) }

// castJSSpaceClass is JavaScript's \s as an RE2 character class body.
const castJSSpaceClass = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

// castJSDot is JavaScript's "." (anything but a line terminator).
const castJSDot = `[^\n\r\x{2028}\x{2029}]`
