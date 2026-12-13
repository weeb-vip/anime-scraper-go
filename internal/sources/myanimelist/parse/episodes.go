package parse

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

// Episode is one row of an anime's episode list, as scrapeEpisode read it.
type Episode struct {
	// Number is the .episode-number text ("" when no row on the page has
	// one). Rows are keyed on it; see EpisodeNumber for the stored value.
	Number string
	// Title is the English title with runs of whitespace collapsed; nil when
	// no row on the page has a title link (the Node scraper then failed on
	// save).
	Title *string
	// TitleJp is the romaji/Japanese line, nil when the row has none.
	TitleJp *string
	// Aired is nil when the date is missing or not "MMM d, yyyy".
	Aired *time.Time
	// Synopsis is what the Node scraper stored as every episode's synopsis:
	// the textContent of the element after the page's first <h2>. (On MAL
	// today that is the first "Alternative Titles" entry, not a synopsis.)
	Synopsis string
}

var reEpisodeSpaces = regexp.MustCompile(`[` + castJSSpaceClass + `]{2,}`)

// ReadEpisodes reads the episode rows. Rows with the same number collapse to
// the last one, in the place the first had, as they did as keys of a JS
// object.
//
// It fails where the Node scraper's per-row lookups threw: a row missing the
// title link, number or air date that other rows have, or a page with rows
// but no <h2> followed by an element. A lookup nothing on the page matches is
// a null instead.
func ReadEpisodes(doc *goquery.Document) ([]Episode, error) {
	rows := doc.Find(".episode-list-data")
	if rows.Length() == 0 {
		return nil, nil
	}

	var out []Episode
	index := map[string]int{}
	var err error
	rows.EachWithBreak(func(_ int, row *goquery.Selection) bool {
		var ep Episode
		ep, err = readEpisodeRow(doc, row)
		if err != nil {
			return false
		}
		key := ep.Number
		if key == "" {
			key = "0"
		}
		if i, ok := index[key]; ok {
			out[i] = ep
			return true
		}
		index[key] = len(out)
		out = append(out, ep)
		return true
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func readEpisodeRow(doc *goquery.Document, row *goquery.Selection) (Episode, error) {
	var ep Episode

	title, found, err := episodeField(doc, row, ".episode-title a")
	if err != nil {
		return ep, err
	}
	if found {
		t := castTrim(reEpisodeSpaces.ReplaceAllString(title, " "))
		ep.Title = &t
	}

	// The Node scraper caught this lookup's failure and used null.
	if jp, found, err := episodeField(doc, row, ".episode-title span:last-child"); err == nil && found {
		t := castTrim(reEpisodeSpaces.ReplaceAllString(jp, " "))
		ep.TitleJp = &t
	}

	number, _, err := episodeField(doc, row, ".episode-number")
	if err != nil {
		return ep, err
	}
	ep.Number = number

	aired, found, err := episodeField(doc, row, ".episode-aired")
	if err != nil {
		return ep, err
	}
	if found {
		ep.Aired = ParseMALDate(aired)
	}

	synopsis, err := episodeSynopsis(doc)
	if err != nil {
		return ep, err
	}
	ep.Synopsis = synopsis
	return ep, nil
}

// episodeField is ClusterManager.findOneGivenElement: when nothing on the
// page matches sel it is null (found false); when something does but not in
// this row, it fails as element.$eval did.
func episodeField(doc *goquery.Document, row *goquery.Selection, sel string) (string, bool, error) {
	if !Exists(doc, sel) {
		return "", false, nil
	}
	m := row.Find(sel).First()
	if m.Length() == 0 {
		return "", false, fmt.Errorf("failed to find element matching selector %q", sel)
	}
	return m.Text(), true, nil
}

// episodeSynopsis is `firstH2.nextElementSibling.textContent`.
func episodeSynopsis(doc *goquery.Document) (string, error) {
	h2 := doc.Find("h2").First()
	if h2.Length() == 0 {
		return "", errors.New("Evaluation failed: TypeError: Cannot read properties of undefined (reading 'nextElementSibling')")
	}
	next := h2.Next()
	if next.Length() == 0 {
		return "", errors.New("Evaluation failed: TypeError: Cannot read properties of null (reading 'textContent')")
	}
	return next.Text(), nil
}

// HasEpisodePagination says whether the list is split into pages.
func HasEpisodePagination(doc *goquery.Document) bool {
	return Exists(doc, ".pagination")
}

// NextEpisodePage is the href of the pagination link after the current one,
// or "" on the last page. It fails when the pagination has no current link,
// as the Node scraper did.
//
// The Node scraper also failed on the last page (it read .href off a null
// sibling) and on a sibling that is not a link; both are "no next page" here.
func NextEpisodePage(doc *goquery.Document) (string, error) {
	current := doc.Find(".pagination .link.current").First()
	if current.Length() == 0 {
		return "", errors.New("Evaluation failed: TypeError: Cannot read properties of undefined (reading 'nextElementSibling')")
	}
	href, _ := current.Next().Attr("href")
	return href, nil
}

// EpisodeNumber is the episode column's value for an .episode-number text:
// the Node scraper handed the text to Postgres, which reads it as an integer
// (surrounding whitespace allowed) or rejects the row. "" is episode 0.
func EpisodeNumber(text string) (int, error) {
	if text == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(strings.Trim(text, " \t\n\r\v\f"), 10, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid input syntax for type integer: %q", text)
	}
	return int(n), nil
}

var (
	reMALDate = regexp.MustCompile(`(?is)^(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec|[jfmasond]) (3[01]|[0-2]?\d), (\d{1,4})(.*)$`)
	malMonths = map[string]time.Month{
		"jan": time.January, "feb": time.February, "mar": time.March, "apr": time.April,
		"may": time.May, "jun": time.June, "jul": time.July, "aug": time.August,
		"sep": time.September, "oct": time.October, "nov": time.November, "dec": time.December,
		// date-fns falls back to the one-letter month, first match wins.
		"j": time.January, "f": time.February, "m": time.March, "a": time.April,
		"s": time.September, "o": time.October, "n": time.November, "d": time.December,
	}
)

// ParseMALDate is date-fns `parse(s, 'MMM d, yyyy', ...)` followed by
// isValid, at UTC midnight: strict about the leading text (no leading space,
// single spaces), tolerant of trailing whitespace, and nil for an impossible
// day such as Feb 30.
func ParseMALDate(s string) *time.Time {
	m := reMALDate.FindStringSubmatch(s)
	if m == nil {
		return nil
	}
	if strings.TrimFunc(m[4], castIsJSSpace) != "" {
		return nil
	}
	month := malMonths[strings.ToLower(m[1])]
	day, _ := strconv.Atoi(m[2])
	year, _ := strconv.Atoi(m[3])
	t := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	if day < 1 || t.Day() != day || t.Month() != month {
		return nil
	}
	return &t
}
