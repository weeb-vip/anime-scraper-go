package mangadex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/mangaupdates"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// manga is the part of a MangaDex manga object we read.
type manga struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Attributes struct {
		Title     langMap   `json:"title"`
		AltTitles []langMap `json:"altTitles"`
		// Links is an object, or [] when the manga has none.
		Links  json.RawMessage `json:"links"`
		Status *string         `json:"status"`
		Tags   []struct {
			ID         string `json:"id"`
			Attributes struct {
				Name langMap `json:"name"`
			} `json:"attributes"`
		} `json:"tags"`
		UpdatedAt string `json:"updatedAt"`
	} `json:"attributes"`
}

// langMap is a MangaDex localised string ({"en": "..."}). MangaDex's PHP
// encoder writes an empty one as [] rather than {}; that, and null, decode
// as empty. A value that is not a string is skipped.
type langMap map[string]string

func (m *langMap) UnmarshalJSON(b []byte) error {
	*m = langMap{}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		var list []json.RawMessage
		if json.Unmarshal(b, &list) == nil && len(list) == 0 {
			return nil // []
		}
		if string(bytes.TrimSpace(b)) == "null" {
			return nil
		}
		return err
	}
	for k, v := range raw {
		var s string
		if json.Unmarshal(v, &s) == nil {
			(*m)[k] = s
		}
	}
	return nil
}

// volatile are the manga object's fields that change with every chapter
// upload, not with the title; they are dropped from the stored payload so
// its hash moves only when the title does.
var volatile = []string{"latestUploadedChapter", "availableTranslatedLanguages", "version", "updatedAt"}

// Payload is a manga object without its volatile attributes.
func Payload(raw json.RawMessage) (json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("mangadex: decoding manga: %w", err)
	}
	var attrs map[string]json.RawMessage
	if err := json.Unmarshal(m["attributes"], &attrs); err == nil && attrs != nil {
		for _, k := range volatile {
			delete(attrs, k)
		}
		b, err := json.Marshal(attrs)
		if err != nil {
			return nil, err
		}
		m["attributes"] = b
	}
	delete(m, "relationships")
	return json.Marshal(m)
}

var statuses = map[string]string{
	"ongoing": "RELEASING", "completed": "FINISHED", "hiatus": "HIATUS", "cancelled": "CANCELLED",
}

// Links are the ids a manga names in other sources.
type Links struct {
	MAL int
	// MangaUpdates is the decimal series id ("" when absent, not a slug, or
	// refused: see OldMU).
	MangaUpdates string
	// OldMU is a "mu" value that is an old numeric MangaUpdates id (all
	// digits, six or fewer), refused rather than read as a slug.
	OldMU   string
	AniList int
}

// ParseLinks reads attributes.links.
func ParseLinks(raw json.RawMessage) Links {
	var out Links
	var rawMap map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &rawMap) != nil {
		return out // null, [] or something else: no links
	}
	// Each link on its own: one that is not a string (null, a number) is
	// skipped, not a reason to drop the others.
	m := map[string]string{}
	for k, v := range rawMap {
		var s string
		if json.Unmarshal(v, &s) == nil {
			m[k] = s
		}
	}
	if n, err := strconv.Atoi(strings.TrimSpace(m["mal"])); err == nil && n > 0 {
		out.MAL = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(m["al"])); err == nil && n > 0 {
		out.AniList = n
	}
	if mu := strings.TrimSpace(m["mu"]); mu != "" {
		// MangaDex's "mu" is the website's base36 slug. Old entries still
		// hold the retired numeric ids (all digits, up to six): those name
		// no series any more and are refused, not decoded as slugs (a
		// seven-character slug can be all digits too, and is read as one).
		// Eight or more digits are the decimal id itself: the largest
		// seven-character slug, 36^7-1, has eleven decimal digits, but no
		// slug is longer than seven characters.
		switch {
		case isOldNumericID(mu):
			out.OldMU = mu
		case len(mu) >= 8 && allDigits(mu):
			if n, err := strconv.ParseInt(mu, 10, 64); err == nil && n > 0 {
				out.MangaUpdates = strconv.FormatInt(n, 10)
			}
		default:
			if id, err := mangaupdates.ParseSlug(mu); err == nil {
				out.MangaUpdates = id
			}
		}
	}
	return out
}

// MapManga maps one manga object (as JSON) to a work record.
//
// CrossRefs carry the MAL id (how the manga is matched to our work) and the
// MangaUpdates id (linked to that work as the crosswalk). MangaDex's AniList
// link is not used: our works get their AniList ids from AniList's own idMal,
// and a second, user-edited claim could link an AniList id to the wrong work
// ahead of it.
func MapManga(raw json.RawMessage) (*catalog.Record, error) {
	var m manga
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("mangadex: decoding manga: %w", err)
	}
	if m.ID == "" || (m.Type != "" && m.Type != "manga") {
		return nil, fmt.Errorf("mangadex: not a manga object (type %q)", m.Type)
	}
	id := strings.ToLower(m.ID)
	rec := &catalog.Record{
		Ref: catalog.Ref{Kind: taxonomy.MediaWork, Source: taxonomy.SourceMangaDex, SourceID: id},
		URL: "https://mangadex.org/title/" + id,
	}
	addTitle := func(lang, text string) {
		if t := strings.TrimSpace(text); t != "" {
			rec.Titles = append(rec.Titles, catalog.Title{Lang: lang, Text: t})
		}
	}
	for _, code := range sortedKeys(m.Attributes.Title) {
		addTitle(titleLang(code), m.Attributes.Title[code])
	}
	for _, alt := range m.Attributes.AltTitles {
		for _, code := range sortedKeys(alt) {
			addTitle("synonym", alt[code])
		}
	}
	if m.Attributes.Status != nil {
		if s, ok := statuses[*m.Attributes.Status]; ok {
			rec.Status = &s
		}
	}
	for _, t := range m.Attributes.Tags {
		if t.ID == "" {
			continue
		}
		rec.Tags = append(rec.Tags, taxonomy.SourceTag{
			Source: taxonomy.SourceMangaDex, Key: "tag:" + strings.ToLower(t.ID), Name: t.Attributes.Name["en"],
		})
	}
	links := ParseLinks(m.Attributes.Links)
	if links.MAL > 0 {
		rec.CrossRefs = append(rec.CrossRefs, catalog.Ref{
			Kind: taxonomy.MediaWork, Source: taxonomy.SourceMyAnimeList, SourceID: strconv.Itoa(links.MAL),
		})
	}
	if links.MangaUpdates != "" {
		rec.CrossRefs = append(rec.CrossRefs, catalog.Ref{
			Kind: taxonomy.MediaWork, Source: taxonomy.SourceMangaUpdate, SourceID: links.MangaUpdates,
		})
	}
	return rec, nil
}

// titleLang maps MangaDex's title language codes ("en", "ja", "ja-ro") to a
// Title.Lang. The main title is in one language; anything else is a synonym.
func titleLang(code string) string {
	switch code {
	case "en":
		return "en"
	case "ja":
		return "ja"
	case "ja-ro":
		return "romaji"
	}
	return "synonym"
}

// updatedAt is a manga's attributes.updatedAt and id. It reads only those
// two fields, so a record that does not map still pages.
func updatedAt(raw json.RawMessage) (time.Time, string) {
	var m struct {
		ID         string `json:"id"`
		Attributes struct {
			UpdatedAt string `json:"updatedAt"`
		} `json:"attributes"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return time.Time{}, ""
	}
	t, err := time.Parse(time.RFC3339, m.Attributes.UpdatedAt)
	if err != nil {
		return time.Time{}, strings.ToLower(m.ID)
	}
	return t, strings.ToLower(m.ID)
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func isOldNumericID(s string) bool {
	return len(s) > 0 && len(s) <= 6 && allDigits(s)
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
