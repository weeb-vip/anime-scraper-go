package catalog

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// Field is one merged field, named independently of the table it lands in.
type Field string

const (
	FieldTitleRomaji Field = "title_romaji"
	FieldTitleEn     Field = "title_en"
	FieldTitleNative Field = "title_native"
	FieldSynopsis    Field = "synopsis"
	FieldStartDate   Field = "start_date"
	FieldEndDate     Field = "end_date"
	FieldStatus      Field = "status"
	FieldEpisodes    Field = "episodes"
	FieldDuration    Field = "duration"
	FieldChapters    Field = "chapters"
	FieldVolumes     Field = "volumes"
	FieldImage       Field = "image"
	// FieldSourceWork is the one relation stored on a row: the work an anime
	// adapts (anime.source_work_id). Other relations stay in source_record.
	FieldSourceWork Field = "source_work"
)

// Fields is the merge order (also the order changes are reported in).
var Fields = []Field{
	FieldTitleRomaji, FieldTitleEn, FieldTitleNative, FieldSynopsis,
	FieldStartDate, FieldEndDate, FieldStatus,
	FieldEpisodes, FieldDuration, FieldChapters, FieldVolumes,
	FieldImage, FieldSourceWork,
}

// columns maps each field to its column; field_provenance.field holds the
// column name, so an admin locks the column they see.
var columns = map[taxonomy.MediaKind]map[Field]string{
	taxonomy.MediaAnime: {
		FieldTitleRomaji: "title_romaji",
		FieldTitleEn:     "title_en",
		FieldTitleNative: "title_jp",
		FieldSynopsis:    "synopsis",
		FieldStartDate:   "start_date",
		FieldEndDate:     "end_date",
		FieldStatus:      "status",
		FieldEpisodes:    "episodes",
		FieldDuration:    "duration",
		FieldImage:       "image_url",
		FieldSourceWork:  "source_work_id",
	},
	taxonomy.MediaWork: {
		FieldTitleRomaji: "title_romaji",
		FieldTitleEn:     "title_en",
		FieldTitleNative: "title_jp",
		FieldSynopsis:    "synopsis",
		FieldStartDate:   "published_from",
		FieldEndDate:     "published_to",
		FieldStatus:      "status",
		FieldChapters:    "chapters",
		FieldVolumes:     "volumes",
		FieldImage:       "image_url",
	},
}

// Column is the column a field is stored in for kind, or "" when kind has no
// such column.
func Column(kind taxonomy.MediaKind, f Field) string {
	return columns[kind][f]
}

// Values are field values in the columns' vocabulary (MAL's status strings,
// MAL's duration text). A missing key means the source does not say. Value
// types: string, int, time.Time (a full date), PartialDate, Image.
type Values map[Field]any

// PartialDate is a date known to the month only.
type PartialDate struct{ Year, Month int }

// Time is the first of the month.
func (p PartialDate) Time() time.Time {
	return time.Date(p.Year, time.Month(p.Month), 1, 0, 0, 0, 0, time.UTC)
}

// Image is a picture URL and its width in pixels (0 when unknown).
type Image struct {
	URL   string
	Width int
}

// columnValue is what is written to the column.
func columnValue(v any) any {
	switch x := v.(type) {
	case PartialDate:
		return x.Time()
	case Image:
		return x.URL
	}
	return v
}

func sameValue(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	a, b = columnValue(a), columnValue(b)
	if ta, ok := a.(time.Time); ok {
		tb, ok := b.(time.Time)
		if !ok {
			return false
		}
		ya, ma, da := ta.UTC().Date()
		yb, mb, db := tb.UTC().Date()
		return ya == yb && ma == mb && da == db
	}
	return a == b
}

// Display is a value as the dry run prints it.
func Display(v any) string {
	switch x := columnValue(v).(type) {
	case nil:
		return "<empty>"
	case string:
		if len(x) > 80 {
			x = x[:77] + "..."
		}
		return fmt.Sprintf("%q", x)
	case time.Time:
		return x.UTC().Format("2006-01-02")
	default:
		return fmt.Sprint(x)
	}
}

// Status vocabularies: anime.status and work.status hold MAL's words, so a
// source's status enum is translated before it is compared or written. A
// status with no MAL word (an anime CANCELLED or on HIATUS) is treated as the
// source not saying.
var animeStatus = map[string]string{
	"FINISHED":         "Finished Airing",
	"RELEASING":        "Currently Airing",
	"NOT_YET_RELEASED": "Not yet aired",
}

var workStatus = map[string]string{
	"FINISHED":         "Finished",
	"RELEASING":        "Publishing",
	"NOT_YET_RELEASED": "Not yet published",
	"HIATUS":           "On Hiatus",
	"CANCELLED":        "Discontinued",
}

// animeTypes and workTypes are a new row's type column, from Record.Format.
var animeTypes = map[string]string{
	"TV": "TV", "TV_SHORT": "TV", "MOVIE": "Movie", "SPECIAL": "Special",
	"OVA": "OVA", "ONA": "ONA", "MUSIC": "Music",
}

var workTypes = map[string]string{
	"MANGA": "MANGA", "NOVEL": "LIGHT_NOVEL", "ONE_SHOT": "ONE_SHOT",
}

// WorkResolver finds our work for a source's ref, or "".
type WorkResolver func(ctx context.Context, ref Ref) (string, error)

// RecordValues maps a record to field values for kind.
//
// Dates: a full date is a time.Time; a date known to the month is a
// PartialDate, which the merger only uses for an empty column when no source
// has the full date; a year alone is dropped.
func RecordValues(ctx context.Context, kind taxonomy.MediaKind, rec *Record, resolveWork WorkResolver) (Values, error) {
	v := Values{}
	for _, t := range rec.Titles {
		text := strings.TrimSpace(t.Text)
		if text == "" {
			continue
		}
		var f Field
		switch t.Lang {
		case "romaji":
			f = FieldTitleRomaji
		case "en":
			f = FieldTitleEn
		case "ja":
			f = FieldTitleNative
		default:
			continue
		}
		if _, ok := v[f]; !ok {
			v[f] = text
		}
	}
	if s := trimmed(rec.Synopsis); s != "" {
		v[FieldSynopsis] = s
	}
	if rec.Status != nil {
		table := animeStatus
		if kind == taxonomy.MediaWork {
			table = workStatus
		}
		if s, ok := table[*rec.Status]; ok {
			v[FieldStatus] = s
		}
	}
	if d := dateValue(rec.StartDate); d != nil {
		v[FieldStartDate] = d
	}
	if d := dateValue(rec.EndDate); d != nil {
		v[FieldEndDate] = d
	}
	if kind == taxonomy.MediaAnime {
		if n := positive(rec.Episodes); n != nil {
			v[FieldEpisodes] = *n
		}
		if n := positive(rec.DurationMin); n != nil {
			v[FieldDuration] = durationText(*n, rec.Format, rec.Episodes)
		}
	} else {
		if n := positive(rec.Chapters); n != nil {
			v[FieldChapters] = *n
		}
		if n := positive(rec.Volumes); n != nil {
			v[FieldVolumes] = *n
		}
	}
	if u := trimmed(rec.ImageURL); u != "" {
		w := nominalImageWidth[rec.Ref.Source]
		if rec.ImageWidth != nil && *rec.ImageWidth > 0 {
			w = *rec.ImageWidth
		}
		v[FieldImage] = Image{URL: u, Width: w}
	}
	if kind == taxonomy.MediaAnime && resolveWork != nil {
		for _, rel := range rec.Relations {
			if rel.Type != "source" || rel.Ref.Kind != taxonomy.MediaWork {
				continue
			}
			id, err := resolveWork(ctx, rel.Ref)
			if err != nil {
				return nil, err
			}
			if id != "" {
				v[FieldSourceWork] = id
				break
			}
		}
	}
	return v, nil
}

func dateValue(d *Date) any {
	switch {
	case d == nil || d.Year == 0 || d.Month == 0:
		return nil
	case d.Day == 0:
		return PartialDate{Year: d.Year, Month: d.Month}
	}
	return time.Date(d.Year, time.Month(d.Month), d.Day, 0, 0, 0, 0, time.UTC)
}

// durationText is MAL's duration wording: "24 min. per ep." for a series,
// "1 hr. 55 min." for a film or a single episode.
func durationText(minutes int, format *string, episodes *int) string {
	single := (format != nil && *format == "MOVIE") || (episodes != nil && *episodes == 1)
	if !single {
		return fmt.Sprintf("%d min. per ep.", minutes)
	}
	h, m := minutes/60, minutes%60
	switch {
	case h == 0:
		return fmt.Sprintf("%d min.", m)
	case m == 0:
		return fmt.Sprintf("%d hr.", h)
	}
	return fmt.Sprintf("%d hr. %d min.", h, m)
}

func trimmed(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

func positive(n *int) *int {
	if n == nil || *n <= 0 {
		return nil
	}
	return n
}

// StatusEnum is the Record status for a status column's word (MAL's
// vocabulary, as anime.status and work.status hold it), or "" for a word
// with no enum.
func StatusEnum(kind taxonomy.MediaKind, word string) string {
	table := animeStatus
	if kind == taxonomy.MediaWork {
		table = workStatus
	}
	for enum, w := range table {
		if w == word {
			return enum
		}
	}
	return ""
}

// NominalImageWidth is the width a source's picture is taken to have when
// the source does not say (0 for a source with none on record).
func NominalImageWidth(source string) int {
	return nominalImageWidth[source]
}
