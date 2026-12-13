package anilist

import (
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// media is the Media fragment's shape.
type media struct {
	ID              int     `json:"id"`
	IDMal           *int    `json:"idMal"`
	Type            string  `json:"type"`
	Format          *string `json:"format"`
	Status          *string `json:"status"`
	CountryOfOrigin *string `json:"countryOfOrigin"`
	IsAdult         bool    `json:"isAdult"`
	SiteURL         string  `json:"siteUrl"`
	UpdatedAt       int64   `json:"updatedAt"`
	Title           struct {
		Romaji  *string `json:"romaji"`
		English *string `json:"english"`
		Native  *string `json:"native"`
	} `json:"title"`
	Synonyms    []string   `json:"synonyms"`
	Description *string    `json:"description"`
	StartDate   *fuzzyDate `json:"startDate"`
	EndDate     *fuzzyDate `json:"endDate"`
	Episodes    *int       `json:"episodes"`
	Duration    *int       `json:"duration"`
	Chapters    *int       `json:"chapters"`
	Volumes     *int       `json:"volumes"`
	CoverImage  struct {
		ExtraLarge *string `json:"extraLarge"`
		Large      *string `json:"large"`
	} `json:"coverImage"`
	AverageScore *int     `json:"averageScore"`
	Popularity   *int     `json:"popularity"`
	Genres       []string `json:"genres"`
	Tags         []struct {
		ID               int    `json:"id"`
		Name             string `json:"name"`
		Rank             *int   `json:"rank"`
		IsMediaSpoiler   bool   `json:"isMediaSpoiler"`
		IsGeneralSpoiler bool   `json:"isGeneralSpoiler"`
	} `json:"tags"`
	Relations struct {
		Edges []struct {
			RelationType string `json:"relationType"`
			Node         struct {
				ID    int    `json:"id"`
				IDMal *int   `json:"idMal"`
				Type  string `json:"type"`
			} `json:"node"`
		} `json:"edges"`
	} `json:"relations"`
}

type fuzzyDate struct {
	Year  *int `json:"year"`
	Month *int `json:"month"`
	Day   *int `json:"day"`
}

// Nominal cover widths: AniList does not report image sizes; extraLarge is
// served ~460px wide, large ~230px.
const (
	extraLargeWidth = 460
	largeWidth      = 230
)

// KindFor is the catalog kind for an AniList MediaType.
func KindFor(mediaType string) (taxonomy.MediaKind, error) {
	switch mediaType {
	case "ANIME":
		return taxonomy.MediaAnime, nil
	case "MANGA":
		return taxonomy.MediaWork, nil
	}
	return "", fmt.Errorf("anilist: unknown media type %q", mediaType)
}

// MediaType is the AniList MediaType for a catalog kind.
func MediaType(kind taxonomy.MediaKind) string {
	if kind == taxonomy.MediaWork {
		return "MANGA"
	}
	return "ANIME"
}

// MapMedia maps one Media object (as JSON) to a record.
func MapMedia(raw json.RawMessage) (*catalog.Record, error) {
	var m media
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("anilist: decoding media: %w", err)
	}
	kind, err := KindFor(m.Type)
	if err != nil {
		return nil, err
	}
	rec := &catalog.Record{
		Ref:         catalog.Ref{Kind: kind, Source: taxonomy.SourceAniList, SourceID: strconv.Itoa(m.ID)},
		URL:         m.SiteURL,
		Format:      m.Format,
		Status:      m.Status,
		StartDate:   date(m.StartDate),
		EndDate:     date(m.EndDate),
		Episodes:    m.Episodes,
		DurationMin: m.Duration,
		Chapters:    m.Chapters,
		Volumes:     m.Volumes,
		Popularity:  m.Popularity,
	}
	addTitle := func(lang string, s *string) {
		if s != nil && strings.TrimSpace(*s) != "" {
			rec.Titles = append(rec.Titles, catalog.Title{Lang: lang, Text: strings.TrimSpace(*s)})
		}
	}
	addTitle("romaji", m.Title.Romaji)
	addTitle("en", m.Title.English)
	addTitle("ja", m.Title.Native)
	for i := range m.Synonyms {
		addTitle("synonym", &m.Synonyms[i])
	}
	if m.Description != nil {
		if s := StripHTML(*m.Description); s != "" {
			rec.Synopsis = &s
		}
	}
	switch {
	case m.CoverImage.ExtraLarge != nil && *m.CoverImage.ExtraLarge != "":
		w := extraLargeWidth
		rec.ImageURL, rec.ImageWidth = m.CoverImage.ExtraLarge, &w
	case m.CoverImage.Large != nil && *m.CoverImage.Large != "":
		w := largeWidth
		rec.ImageURL, rec.ImageWidth = m.CoverImage.Large, &w
	}
	if m.AverageScore != nil {
		s := float64(*m.AverageScore)
		rec.Score = &s
	}
	for _, g := range m.Genres {
		rec.Tags = append(rec.Tags, taxonomy.SourceTag{
			Source: taxonomy.SourceAniList, Key: "genre:" + taxonomy.KeyFor(g), Name: g,
		})
	}
	for _, t := range m.Tags {
		rec.Tags = append(rec.Tags, taxonomy.SourceTag{
			Source: taxonomy.SourceAniList, Key: "tag:" + strconv.Itoa(t.ID), Name: t.Name,
			Rank: t.Rank, Spoiler: t.IsMediaSpoiler || t.IsGeneralSpoiler,
		})
	}
	if m.IDMal != nil && *m.IDMal > 0 {
		rec.CrossRefs = append(rec.CrossRefs, catalog.Ref{
			Kind: kind, Source: taxonomy.SourceMyAnimeList, SourceID: strconv.Itoa(*m.IDMal),
		})
	}
	for _, e := range m.Relations.Edges {
		nodeKind, err := KindFor(e.Node.Type)
		if err != nil || e.Node.ID == 0 {
			continue
		}
		rec.Relations = append(rec.Relations, catalog.Relation{
			Type: strings.ToLower(e.RelationType),
			Ref:  catalog.Ref{Kind: nodeKind, Source: taxonomy.SourceAniList, SourceID: strconv.Itoa(e.Node.ID)},
		})
	}
	return rec, nil
}

func date(d *fuzzyDate) *catalog.Date {
	if d == nil || d.Year == nil || *d.Year == 0 {
		return nil
	}
	out := &catalog.Date{Year: *d.Year}
	if d.Month != nil {
		out.Month = *d.Month
		if d.Day != nil {
			out.Day = *d.Day
		}
	}
	return out
}

var (
	reBreakNL = regexp.MustCompile(`(?i)\n?(<br\s*/?>)\n?`)
	reBreak   = regexp.MustCompile(`(?i)<br\s*/?>`)
	reTag     = regexp.MustCompile(`<[^>]*>`)
	reBlank   = regexp.MustCompile(`\n[ \t]*\n(?:[ \t]*\n)+`)
	reSpaceNL = regexp.MustCompile(`[ \t]+\n`)
)

// StripHTML turns AniList's description (HTML-ish: <br>, <i>, <b>, entities)
// into plain text, keeping paragraph breaks.
func StripHTML(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	// AniList writes "\n<br><br>\n" between paragraphs: drop the newlines
	// that only accompany a <br>, then turn each <br> into one.
	s = reBreakNL.ReplaceAllString(s, "$1")
	s = reBreak.ReplaceAllString(s, "\n")
	s = reTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = reSpaceNL.ReplaceAllString(s, "\n")
	s = reBlank.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}
