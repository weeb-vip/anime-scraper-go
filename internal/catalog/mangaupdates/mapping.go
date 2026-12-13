package mangaupdates

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// series is the part of GET /v1/series/{id} we read.
type series struct {
	SeriesID   int64  `json:"series_id"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	Associated []struct {
		Title string `json:"title"`
	} `json:"associated"`
	Type           string   `json:"type"`
	BayesianRating *float64 `json:"bayesian_rating"`
	Genres         []struct {
		Genre string `json:"genre"`
	} `json:"genres"`
	Status string `json:"status"`
}

// volatile are the answer's fields that move without the series' own
// details changing: ranks, ratings and their vote counts, recommendation
// lists, the latest scanlated chapter and the last-updated stamp. They are
// dropped from the stored payload so its hash only moves when the series
// does (the record still maps them, e.g. the score, when it is stored).
var volatile = []string{
	"rank", "recommendations", "category_recommendations",
	"bayesian_rating", "rating_votes", "latest_chapter", "last_updated",
}

// Payload is the answer without its volatile fields.
func Payload(raw json.RawMessage) (json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("mangaupdates: decoding series: %w", err)
	}
	for _, k := range volatile {
		delete(m, k)
	}
	return json.Marshal(m)
}

// formats maps a series type to Record.Format. Other types (artbooks, drama
// CDs, the regional comic types) say nothing.
var formats = map[string]string{
	"Manga": "MANGA", "Manhwa": "MANGA", "Manhua": "MANGA", "OEL": "MANGA",
	"Doujinshi": "MANGA", "Novel": "NOVEL",
}

// MapSeries maps one series (as JSON) to a work record.
//
// MangaUpdates is first in precedence.go for a work's status, chapters and
// volumes, so those are mapped carefully:
//
//   - status and counts come from the first line of the free-text status,
//     which describes the original release ("27 Volumes (Complete)"; later
//     lines are other editions: "18 Kanzenban Volumes (Complete)");
//   - latest_chapter is NOT used as the chapter count: it follows scanlation
//     releases across editions and overshoots (174 for Fullmetal Alchemist,
//     which has 108 chapters); chapters are set only when the status line
//     counts chapters ("150 Chapters (Complete)", typical of webtoons);
//   - "completed" is not the publication status: it says the series is
//     completely scanlated.
//
// Titles are kept (MangaUpdates is not first for titles, so they only fill
// source_record); the synopsis (Markdown, with editors' notes) and the cover
// are not mapped.
func MapSeries(raw json.RawMessage) (*catalog.Record, error) {
	var s series
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("mangaupdates: decoding series: %w", err)
	}
	if s.SeriesID <= 0 {
		return nil, fmt.Errorf("mangaupdates: series without an id")
	}
	rec := &catalog.Record{
		Ref: catalog.Ref{
			Kind: taxonomy.MediaWork, Source: taxonomy.SourceMangaUpdate,
			SourceID: strconv.FormatInt(s.SeriesID, 10),
		},
		URL:   s.URL,
		Score: s.BayesianRating,
	}
	if f, ok := formats[s.Type]; ok {
		rec.Format = &f
	}
	if t := strings.TrimSpace(s.Title); t != "" {
		rec.Titles = append(rec.Titles, catalog.Title{Lang: "romaji", Text: t})
	}
	for _, a := range s.Associated {
		if t := strings.TrimSpace(a.Title); t != "" {
			rec.Titles = append(rec.Titles, catalog.Title{Lang: "synonym", Text: t})
		}
	}
	st := ParseStatus(s.Status)
	rec.Status, rec.Volumes, rec.Chapters = st.Status, st.Volumes, st.Chapters
	seen := map[string]bool{}
	for _, g := range s.Genres {
		name := strings.TrimSpace(g.Genre)
		key := "genre:" + taxonomy.KeyFor(name)
		if name == "" || seen[key] {
			continue
		}
		seen[key] = true
		rec.Tags = append(rec.Tags, taxonomy.SourceTag{Source: taxonomy.SourceMangaUpdate, Key: key, Name: name})
	}
	return rec, nil
}

// Status is what the free-text status line says.
type Status struct {
	Status   *string // FINISHED, RELEASING, HIATUS, CANCELLED
	Volumes  *int
	Chapters *int
}

// "27 Volumes (Complete)", "1 Volume (Complete)", "150 Webtoon Chapters
// (Ongoing)", "116 Volumes (Ongoing)", "(Ongoing)".
var (
	reIncomplete = regexp.MustCompile(`\bincomplete\b`)
	reComplete   = regexp.MustCompile(`\b(?:complete|completed|finished)\b`)
	reOngoing    = regexp.MustCompile(`\bongoing\b`)
	reHiatus     = regexp.MustCompile(`\bhiatus\b`)
	reCancelled  = regexp.MustCompile(`\b(?:cancel(?:l?ed)?|discontinued|axed)\b`)
)

// reStatusLine reads the start of the line: an optional count and unit,
// then the first parenthesised word. Whatever follows ("+ 3 side
// stories", a second bracket) is ignored.
var reBareWord = regexp.MustCompile(`^[A-Za-z]+\.?$`)

var reStatusLine = regexp.MustCompile(`^\s*(?:(\d+)\s+([^(]*))?(?:\(([^)]*)\))?`)

// ParseStatus reads the first line of a series' status text.
func ParseStatus(text string) Status {
	var out Status
	line := ""
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(l) != "" {
			line = strings.TrimSpace(l)
			break
		}
	}
	m := reStatusLine.FindStringSubmatch(line)
	if m == nil {
		return out
	}
	if m[1] != "" {
		n, err := strconv.Atoi(m[1])
		unit := strings.ToLower(m[2])
		if err == nil && n > 0 {
			switch {
			case strings.Contains(unit, "volume"):
				out.Volumes = &n
			case strings.Contains(unit, "chapter"):
				out.Chapters = &n
			}
		}
	}
	word := strings.ToLower(m[3])
	if word == "" && m[1] == "" && reBareWord.MatchString(line) {
		// No count and no brackets, just the word: "Complete", "Ongoing".
		word = strings.ToLower(line)
	}
	var st string
	// Whole words only: "(Incomplete)" is not "complete", and says nothing
	// sure about why it stopped, so it gives no status at all.
	switch {
	case reIncomplete.MatchString(word):
	case reComplete.MatchString(word):
		st = "FINISHED"
	case reOngoing.MatchString(word):
		st = "RELEASING"
	case reHiatus.MatchString(word):
		st = "HIATUS"
	case reCancelled.MatchString(word):
		st = "CANCELLED"
	}
	if st != "" {
		out.Status = &st
	}
	return out
}
