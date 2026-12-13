package parse

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/PuerkitoBio/goquery"
)

// AnimePage is what the Node scraper's scrapeAnimePage read off an anime
// page, field for field. A nil pointer or list is a value Node left null,
// undefined or falsy (the anime repository skips those, so they are the same
// thing to the database).
type AnimePage struct {
	// Sidebar is every "#content td .spaceit_pad" row, keyed the way Node
	// keyed `res`: the row's first span text lowercased with ':' removed,
	// valued with the row's textContent minus that span text, trimmed. A row
	// with no span is keyed "undefined". Later rows overwrite earlier ones.
	Sidebar map[string]string

	ImageURL      *string
	Ranking       *int
	AnidbID       *string
	TitleEn       *string
	TitleJp       *string
	TitleSynonyms []string
	Type          *string
	Episodes      *int
	Status        *string
	StartDate     *time.Time
	EndDate       *time.Time
	// Genres is never nil: Node always wrote an array, [] when the row was
	// missing.
	Genres    []string
	Duration  *string
	Broadcast *string
	Licensors []string
	Studios   []string
	Source    *string
	Synopsis  *string
	// Rating is the score label ("9.11"), not the sidebar's age rating:
	// that is what Node stored in the rating column.
	Rating *string

	// RankContent is the raw "#2" the rank came from, for the debug line.
	RankContent *string
}

// ErrNoTitle is a page with neither an English nor a Japanese title, which
// is almost always a page that did not load properly. Retrying fixes it.
var ErrNoTitle = errors.New("No english or japanese title, should retry")

// errAnidbNoQuery is Node's TypeError when the AniDB link carried no query
// string: `anidbLink.split('?')[1].split('&')` read a property of undefined
// and failed the item.
var errAnidbNoQuery = errors.New("Cannot read properties of undefined (reading 'split')")

// ReadAnimeSidebar builds Node's `res` from the sidebar rows.
func ReadAnimeSidebar(doc *goquery.Document) map[string]string {
	res := map[string]string{}
	doc.Find("#content td .spaceit_pad").Each(func(_ int, row *goquery.Selection) {
		// Node read the first span with findOneGivenElement and fell back to
		// the string 'undefined' when the row had none.
		field := "undefined"
		if span := row.Find("span").First(); span.Length() > 0 {
			field = span.Text()
		}
		key := "undefined"
		if field != "" {
			key = strings.ReplaceAll(strings.ToLower(field), ":", "")
		}
		// String.prototype.replace with a string pattern: first occurrence.
		res[key] = animeTrim(strings.Replace(row.Text(), field, "", 1))
	})
	return res
}

// ReadAnimePage reads an anime page. It fails, as Node did, when the page
// has no English or Japanese title, and when the AniDB link has no query.
func ReadAnimePage(doc *goquery.Document) (*AnimePage, error) {
	res := ReadAnimeSidebar(doc)

	// res['synopsis'] = pageFindOne('p[itemprop="description"]', 'textContent')
	var synopsis *string
	if el := doc.Find(`p[itemprop="description"]`).First(); el.Length() > 0 {
		text := el.Text()
		synopsis = &text
		res["synopsis"] = text
	} else {
		delete(res, "synopsis")
	}

	// res['english'] = res['english'] || titleHeader
	english := res["english"]
	if english == "" {
		english = FindText(doc, ".title-name.h1_bold_none")
	}
	japanese := res["japanese"]
	if english == "" && japanese == "" {
		return nil, ErrNoTitle
	}

	anidbID, err := readAnidbID(doc)
	if err != nil {
		return nil, err
	}

	p := &AnimePage{
		Sidebar:       res,
		AnidbID:       anidbID,
		TitleEn:       animeNonEmpty(english),
		TitleJp:       animeNonEmpty(japanese),
		TitleSynonyms: animeSplitList(res["synonyms"]),
		Type:          animeNonEmpty(res["type"]),
		Status:        animeNonEmpty(res["status"]),
		Genres:        readAnimeGenres(res["genres"]),
		Duration:      animeNonEmpty(res["duration"]),
		Broadcast:     animeNonEmpty(res["broadcast"]),
		Licensors:     animeSplitList(res["licensors"]),
		Studios:       animeSplitList(res["studios"]),
		Source:        animeNonEmpty(res["source"]),
		Synopsis:      synopsis,
		Rating:        animeNonEmpty(FindText(doc, ".score .score-label")),
		ImageURL:      readAnimeImage(doc),
	}
	if p.Synopsis != nil && *p.Synopsis == "" {
		p.Synopsis = nil
	}

	if el := doc.Find(".numbers.ranked strong").First(); el.Length() > 0 {
		rank := el.Text()
		p.RankContent = &rank
		if rank != "" {
			p.Ranking = animeParseInt(strings.Replace(rank, "#", "", 1))
		}
	}

	if eps := res["episodes"]; eps != "" {
		p.Episodes = animeParseInt(eps)
	}

	aired, hasAired := res["aired"]
	p.StartDate, p.EndDate = ParseAired(aired, hasAired)
	return p, nil
}

// readAnidbID is Node's AniDB id: the first external link containing
// "anidb.net/" (default "?aid="), whose query string is reduced to an
// object -- but the reducer dropped the accumulator, so only the LAST
// parameter survives. "?show=anime&aid=6107" gives 6107;
// "?aid=6107&show=anime" gives nothing. Kept as it was.
//
// Node read the browser-resolved anchor.href; the raw attribute gives the
// same answer for an absolute anidb.net link, which is all MAL serves.
func readAnidbID(doc *goquery.Document) (*string, error) {
	link := "?aid="
	doc.Find(".external_links a").EachWithBreak(func(_ int, a *goquery.Selection) bool {
		href, _ := a.Attr("href")
		if strings.Contains(href, "anidb.net/") {
			link = href
			return false
		}
		return true
	})
	parts := strings.Split(link, "?")
	if len(parts) < 2 {
		return nil, errAnidbNoQuery
	}
	items := strings.Split(parts[1], "&")
	kv := strings.Split(items[len(items)-1], "=")
	if kv[0] != "aid" || len(kv) < 2 || kv[1] == "" {
		return nil, nil
	}
	id := kv[1]
	return &id, nil
}

// readAnimeImage is ".leftside img"'s src attribute, or og:image when the
// image has no src (MAL lazy-loads it into data-src, so with scripts blocked
// it never has one). An empty src is kept, as Node's `== null` check did.
func readAnimeImage(doc *goquery.Document) *string {
	if img := doc.Find(".leftside img").First(); img.Length() > 0 {
		if src, ok := img.Attr("src"); ok {
			return &src
		}
	}
	if meta := doc.Find(`meta[property="og:image"]`).First(); meta.Length() > 0 {
		if content, ok := meta.Attr("content"); ok {
			return &content
		}
	}
	return nil
}

// readAnimeGenres splits the Genres row on commas, trims each, and halves
// it: the row's textContent repeats every genre ("ActionAction") because MAL
// puts a hidden itemprop span before each link.
//
// Node's getFirstHalfIfEqual returned null for an odd-length genre, which
// went into the stored array as null; a string list cannot hold null, so
// such a genre is dropped here.
func readAnimeGenres(row string) []string {
	genres := []string{}
	if row == "" {
		return genres
	}
	for _, g := range strings.Split(row, ",") {
		if half, ok := firstHalfIfEqual(animeTrim(g)); ok {
			genres = append(genres, half)
		}
	}
	return genres
}

// firstHalfIfEqual is Node's getFirstHalfIfEqual, length in UTF-16 units.
func firstHalfIfEqual(s string) (string, bool) {
	units := utf16.Encode([]rune(s))
	if len(units)%2 != 0 {
		return "", false
	}
	half := len(units) / 2
	first, second := units[:half], units[half:]
	for i := range first {
		if first[i] != second[i] {
			return s, true
		}
	}
	return string(utf16.Decode(first)), true
}

// animeSplitList is `value ? value.split(',') : null`: items untrimmed.
func animeSplitList(value string) []string {
	if value == "" {
		return nil
	}
	return strings.Split(value, ",")
}

func animeNonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

var reAnimeLeadingInt = regexp.MustCompile(`^[+-]?\d+`)

// animeParseInt is parseInt(s, 10): leading whitespace skipped, then the
// leading digits; nil where JavaScript gives NaN.
func animeParseInt(s string) *int {
	m := reAnimeLeadingInt.FindString(strings.TrimLeftFunc(s, animeIsJSSpace))
	if m == "" {
		return nil
	}
	n, err := strconv.Atoi(m)
	if err != nil {
		return nil
	}
	return &n
}

// ParseAired turns the Aired row into start and end dates the way Node did.
// present says whether the row existed at all (Node's `res['aired'] ==
// undefined`).
//
//   - end: the part after "to", as "LLL d, yyyy", else nil.
//   - start: nil for "Not available" or no row; else the part before "to" as
//     "LLL d, yyyy", then as "yyyy", then "Oct 2025" as Oct 1.
//
// Dates are midnight UTC; date-fns gave midnight in the process's timezone.
func ParseAired(aired string, present bool) (start, end *time.Time) {
	parts := strings.Split(aired, "to")
	if aired != "" && parts[0] != "" {
		start = parseMonthDayYear(animeTrim(parts[0]))
	}
	if aired != "" && len(parts) > 1 && parts[1] != "" {
		end = parseMonthDayYear(animeTrim(parts[1]))
	}

	if !present || strings.ToLower(aired) == "not available" {
		return nil, end
	}
	if start != nil {
		return start, end
	}
	first := animeTrim(parts[0])
	if start = parseYearOnly(first); start != nil {
		return start, end
	}
	var dateParts []string
	for _, f := range strings.Split(first, " ") {
		if f != "" {
			dateParts = append(dateParts, f)
		}
	}
	if len(dateParts) == 2 {
		// 'MMM d, yyyy' matches months exactly as 'LLL' does in en-US.
		return parseMonthDayYear(dateParts[0] + " 1, " + dateParts[1]), end
	}
	// Node left an Invalid Date here (and the write then failed); nil is
	// the closest a *time.Time gets.
	return nil, end
}

var (
	animeMonthAbbr = []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}
	// animeMonthNarrow is date-fns' narrow fallback: the first month whose
	// initial matches ("j" is January, "a" April, "m" March).
	animeMonthNarrow = "jfmamjjasond"
	reAnimeDay       = regexp.MustCompile(`^(3[0-1]|[0-2]?\d)`)
	reAnimeYear      = regexp.MustCompile(`^\d{1,4}`)
)

// parseMonthDayYear is date-fns parse(s, 'LLL d, yyyy'): an abbreviated
// month name (any case; a lone initial as date-fns' narrow fallback), one
// space, a 1-2 digit day valid for the month, ", ", a 1-4 digit year above
// zero, and nothing after but whitespace.
func parseMonthDayYear(s string) *time.Time {
	month, rest, ok := matchAnimeMonth(s)
	if !ok || !strings.HasPrefix(rest, " ") {
		return nil
	}
	rest = rest[1:]
	day := reAnimeDay.FindString(rest)
	if day == "" {
		return nil
	}
	rest = rest[len(day):]
	if !strings.HasPrefix(rest, ", ") {
		return nil
	}
	rest = rest[2:]
	year := reAnimeYear.FindString(rest)
	if year == "" || !animeOnlySpace(rest[len(year):]) {
		return nil
	}
	y, _ := strconv.Atoi(year)
	d, _ := strconv.Atoi(day)
	if y <= 0 || d < 1 || d > daysInAnimeMonth(y, month) {
		return nil
	}
	t := time.Date(y, month, d, 0, 0, 0, 0, time.UTC)
	return &t
}

// parseYearOnly is date-fns parse(s, 'yyyy'): January 1st.
func parseYearOnly(s string) *time.Time {
	year := reAnimeYear.FindString(s)
	if year == "" || !animeOnlySpace(s[len(year):]) {
		return nil
	}
	y, _ := strconv.Atoi(year)
	if y <= 0 {
		return nil
	}
	t := time.Date(y, time.January, 1, 0, 0, 0, 0, time.UTC)
	return &t
}

func matchAnimeMonth(s string) (time.Month, string, bool) {
	if len(s) >= 3 {
		prefix := strings.ToLower(s[:3])
		for i, m := range animeMonthAbbr {
			if prefix == m {
				return time.Month(i + 1), s[3:], true
			}
		}
	}
	if len(s) >= 1 {
		if i := strings.IndexByte(animeMonthNarrow, strings.ToLower(s[:1])[0]); i >= 0 {
			return time.Month(i + 1), s[1:], true
		}
	}
	return 0, "", false
}

func daysInAnimeMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func animeOnlySpace(s string) bool {
	return strings.TrimFunc(s, animeIsJSSpace) == ""
}
