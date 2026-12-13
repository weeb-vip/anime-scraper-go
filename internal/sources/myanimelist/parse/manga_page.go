package parse

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"

	workrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
)

// MAL's sidebar, read as structure rather than as text.
//
// Each row is a label in a <span> followed by its value, and where the value
// is a set of things -- authors, genres, themes -- each one is its own <a>.
// Reading the anchors is the difference between a correct list and splitting
// "Yukimura, Makoto (Story & Art)" on its comma.

// SidebarRow is one row of a manga page's sidebar.
type SidebarRow struct {
	// Label is the span's text without colons, trimmed and lowercased.
	Label string
	// Text is the row's text with the label removed, trimmed.
	Text string
	// Links is the text of each anchor in the row.
	Links []string
	// Hrefs is each anchor's href attribute, in the same order as Links. They
	// are as written in the page: resolve them with myanimelist.Absolute to get
	// what the browser's anchor.href gave. An anchor with no href is "".
	Hrefs []string
}

// mangaIsSpace is JavaScript's \s and String.prototype.trim's whitespace:
// Unicode White_Space plus the BOM, but not NEL.
func mangaIsSpace(r rune) bool {
	return r == '\uFEFF' || (r != '\u0085' && unicode.IsSpace(r))
}

// mangaTrim is String.prototype.trim.
func mangaTrim(s string) string { return strings.TrimFunc(s, mangaIsSpace) }

// mangaNorm is `.replace(/\s+/g, ' ').trim()`.
func mangaNorm(s string) string { return strings.Join(strings.FieldsFunc(s, mangaIsSpace), " ") }

// ReadSidebar reads every `#content td .spaceit_pad` row.
func ReadSidebar(doc *goquery.Document) []SidebarRow {
	rows := []SidebarRow{}
	doc.Find("#content td .spaceit_pad").Each(func(_ int, row *goquery.Selection) {
		span := row.Find("span").First()
		spanText := ""
		if span.Length() > 0 {
			spanText = span.Text()
		}
		label := strings.ToLower(mangaTrim(strings.ReplaceAll(spanText, ":", "")))

		r := SidebarRow{
			Label: label,
			// String.replace with a string pattern replaces the first match only.
			Text:  mangaTrim(strings.Replace(row.Text(), spanText, "", 1)),
			Links: []string{},
			Hrefs: []string{},
		}
		row.Find("a").Each(func(_ int, a *goquery.Selection) {
			r.Links = append(r.Links, mangaTrim(a.Text()))
			href, _ := a.Attr("href")
			r.Hrefs = append(r.Hrefs, href)
		})
		rows = append(rows, r)
	})
	return rows
}

// ReadRomajiTitle is the romanised title from the heading, or "".
//
// Only the heading's own text nodes: MAL nests the English title inside the
// same itemprop="name" span, so its full text runs the two names together.
func ReadRomajiTitle(doc *goquery.Document) string {
	heading := doc.Find(`.h1-title span[itemprop="name"]`).First()
	if heading.Length() == 0 {
		return ""
	}
	var b strings.Builder
	for c := heading.Nodes[0].FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	}
	return mangaTrim(b.String())
}

func findSidebarRow(rows []SidebarRow, label string) *SidebarRow {
	for i := range rows {
		if rows[i].Label == label {
			return &rows[i]
		}
	}
	return nil
}

// RowHrefs is the anchor hrefs on the first row labelled label, paired with
// what RowList returns.
func RowHrefs(rows []SidebarRow, label string) []string {
	if r := findSidebarRow(rows, label); r != nil {
		return r.Hrefs
	}
	return []string{}
}

// RowText is the text of the first row labelled label, or "" (the Node
// scraper's null) when there is none or it is empty.
func RowText(rows []SidebarRow, label string) string {
	if r := findSidebarRow(rows, label); r != nil {
		return r.Text
	}
	return ""
}

// RowList prefers the row's anchors, falling back to its text only when it
// has none, which is how MAL renders a single unlinked value.
func RowList(rows []SidebarRow, label string) []string {
	r := findSidebarRow(rows, label)
	if r == nil {
		return []string{}
	}
	if len(r.Links) > 0 {
		return r.Links
	}
	if r.Text != "" {
		return []string{r.Text}
	}
	return []string{}
}

var reMalNumberJunk = regexp.MustCompile(`[^0-9.]`)

// MalNumber reads "1,234,567" as 1234567, "#377" as 377 and "8.29" as 8.29;
// "Unknown", "" and anything else without a number are nil.
func MalNumber(value string) *float64 {
	if value == "" {
		return nil
	}
	digits := reMalNumberJunk.ReplaceAllString(value, "")
	if digits == "" {
		return nil
	}
	n, err := strconv.ParseFloat(digits, 64)
	if err != nil {
		return nil
	}
	return &n
}

// MalInt is MalNumber for the integer columns.
func MalInt(value string) *int {
	f := MalNumber(value)
	if f == nil {
		return nil
	}
	n := int(*f)
	return &n
}

// mangaWorkTypes maps MAL's Type on a /manga/ page.
var mangaWorkTypes = map[string]workrepo.Type{
	"manga":        workrepo.TypeManga,
	"light novel":  workrepo.TypeLightNovel,
	"novel":        workrepo.TypeNovel,
	"web manga":    workrepo.TypeWebManga,
	"web novel":    workrepo.TypeWebNovel,
	"one-shot":     workrepo.TypeOneShot,
	"oneshot":      workrepo.TypeOneShot,
	"doujinshi":    workrepo.TypeDoujinshi,
	"manhwa":       workrepo.TypeManhwa,
	"manhua":       workrepo.TypeManhua,
	"4-koma manga": workrepo.TypeFourKoma,
	"4-koma":       workrepo.TypeFourKoma,
}

// ToWorkType maps MAL's Type to a work type. Anything unrecognised is MANGA
// rather than dropped: a new label is far likelier than a new shape.
func ToWorkType(value string) workrepo.Type {
	if t, ok := mangaWorkTypes[strings.ToLower(mangaTrim(value))]; ok {
		return t
	}
	return workrepo.TypeManga
}

var reMangaPageID = regexp.MustCompile(`/manga/(\d+)`)

// MalIDFromURL is the id in /manga/<id>/<slug>, or nil.
func MalIDFromURL(u string) *int {
	m := reMangaPageID.FindStringSubmatch(u)
	if m == nil {
		return nil
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return nil
	}
	return &n
}

var mangaMonths = map[string]time.Month{
	"jan": time.January, "feb": time.February, "mar": time.March, "apr": time.April,
	"may": time.May, "jun": time.June, "jul": time.July, "aug": time.August,
	"sep": time.September, "oct": time.October, "nov": time.November, "dec": time.December,
}

// The three date-fns formats parsePublished tried, in order, as the patterns
// date-fns matched them with: 'LLL' an abbreviated month (any case), 'd'
// /3[01]|[12]?\d/, 'yyyy' one to four digits.
var (
	reMangaMonthDayYear = regexp.MustCompile(`(?i)^(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec) (3[01]|[12]?\d), (\d{1,4})$`)
	reMangaMonthYear    = regexp.MustCompile(`(?i)^(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec) (\d{1,4})$`)
	reMangaYear         = regexp.MustCompile(`^(\d{1,4})$`)
)

// mangaDate is y-m-d at UTC midnight, or nil when it is not a real date (date-fns
// rejected day 0, Feb 30 and year 0 the same way).
func mangaDate(year int, month time.Month, day int) *time.Time {
	if year <= 0 || day < 1 {
		return nil
	}
	t := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	if t.Day() != day || t.Month() != month {
		return nil
	}
	return &t
}

func parsePublishedHalf(part string) *time.Time {
	text := mangaTrim(part)
	if text == "" || text == "?" {
		return nil
	}
	if m := reMangaMonthDayYear.FindStringSubmatch(text); m != nil {
		day, _ := strconv.Atoi(m[2])
		year, _ := strconv.Atoi(m[3])
		if t := mangaDate(year, mangaMonths[strings.ToLower(m[1])], day); t != nil {
			return t
		}
	}
	if m := reMangaMonthYear.FindStringSubmatch(text); m != nil {
		year, _ := strconv.Atoi(m[2])
		if t := mangaDate(year, mangaMonths[strings.ToLower(m[1])], 1); t != nil {
			return t
		}
	}
	if m := reMangaYear.FindStringSubmatch(text); m != nil {
		year, _ := strconv.Atoi(m[1])
		if t := mangaDate(year, time.January, 1); t != nil {
			return t
		}
	}
	return nil
}

// ParsePublished reads MAL's Published row: "Aug 13, 2005 to Jul 8, 2021",
// "Aug 13, 2005 to ?", "Apr 1989", "1995". Each half is a full date, a month
// and year (the 1st), or a year (Jan 1st), at UTC midnight. An unparseable
// half is nil rather than an approximate date: a wrong publication date is
// worse than a missing one.
//
// MAL pads the day ("Dec  22, 1995"), so whitespace is collapsed first.
func ParsePublished(value string) (from, to *time.Time) {
	if value == "" || strings.ToLower(mangaTrim(value)) == "not available" {
		return nil, nil
	}
	parts := strings.Split(mangaNormSpaces(value), " to ")
	from = parsePublishedHalf(parts[0])
	if len(parts) > 1 {
		to = parsePublishedHalf(parts[1])
	}
	return from, to
}

// mangaNormSpaces is `.replace(/\s+/g, ' ')` without the trim.
func mangaNormSpaces(s string) string {
	var b strings.Builder
	inSpace := false
	for _, r := range s {
		if mangaIsSpace(r) {
			if !inSpace {
				b.WriteByte(' ')
			}
			inSpace = true
			continue
		}
		inSpace = false
		b.WriteRune(r)
	}
	return b.String()
}
