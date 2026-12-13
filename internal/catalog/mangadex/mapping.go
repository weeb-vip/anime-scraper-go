package mangadex

import (
	"encoding/json"
	"errors"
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
		Title     map[string]string   `json:"title"`
		AltTitles []map[string]string `json:"altTitles"`
		// Links is an object, or [] when the manga has none.
		Links  json.RawMessage `json:"links"`
		Status *string         `json:"status"`
		Tags   []struct {
			ID         string `json:"id"`
			Attributes struct {
				Name map[string]string `json:"name"`
			} `json:"attributes"`
		} `json:"tags"`
		UpdatedAt string `json:"updatedAt"`
	} `json:"attributes"`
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
	// MangaUpdates is the decimal series id ("" when absent or a retired
	// numeric id: see LegacyMU).
	MangaUpdates string
	// LegacyMU is set when the "mu" link is an old numeric MangaUpdates id.
	LegacyMU bool
	AniList  int
}

// ParseLinks reads attributes.links.
func ParseLinks(raw json.RawMessage) Links {
	var out Links
	var m map[string]string
	if len(raw) == 0 || json.Unmarshal(raw, &m) != nil {
		return out // null, [] or something else: no links
	}
	if n, err := strconv.Atoi(strings.TrimSpace(m["mal"])); err == nil && n > 0 {
		out.MAL = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(m["al"])); err == nil && n > 0 {
		out.AniList = n
	}
	if mu := strings.TrimSpace(m["mu"]); mu != "" {
		id, err := mangaupdates.ParseID(mu)
		switch {
		case err == nil:
			out.MangaUpdates = id
		case isLegacy(err):
			out.LegacyMU = true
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

// updatedAt is a manga's attributes.updatedAt.
func updatedAt(raw json.RawMessage) (time.Time, string) {
	var m manga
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

func isLegacy(err error) bool { return errors.Is(err, mangaupdates.ErrLegacyID) }
