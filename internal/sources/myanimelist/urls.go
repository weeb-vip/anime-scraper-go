package myanimelist

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Seasons in MAL's URL spelling.
var seasons = map[string]bool{"spring": true, "summer": true, "fall": true, "winter": true}

// ParseSeasonYear reads "SUMMER_2025" into ("summer", 2025).
func ParseSeasonYear(seasonYear string) (string, int, error) {
	parts := strings.SplitN(seasonYear, "_", 2)
	if len(parts) != 2 {
		return "", 0, fmt.Errorf("Invalid season: %s", seasonYear)
	}
	season := strings.ToLower(parts[0])
	if !seasons[season] {
		return "", 0, fmt.Errorf("Invalid season: %s", parts[0])
	}
	year, err := strconv.Atoi(parts[1])
	if err != nil || year < 1900 || year > 2100 {
		return "", 0, fmt.Errorf("Invalid year: %s", parts[1])
	}
	return season, year, nil
}

// IsValidSeasonYear says whether s is like SUMMER_2025.
func IsValidSeasonYear(s string) bool {
	_, _, err := ParseSeasonYear(s)
	return err == nil
}

// SeasonalURL is a season's page: /anime/season/2025/summer.
func SeasonalURL(seasonYear string) (string, error) {
	season, year, err := ParseSeasonYear(seasonYear)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/anime/season/%d/%s", BaseURL, year, season), nil
}

// AnimeRankingURLs is the 500 pages `collect` walks: /topanime.php?limit=50
// through limit=25000. (The Node scraper incremented before building the
// first URL, so it starts at 50, skipping the top 50; kept as it was.)
func AnimeRankingURLs() []string {
	out := make([]string, 0, 500)
	for i := 1; i <= 500; i++ {
		out = append(out, fmt.Sprintf("%s/topanime.php?limit=%d", BaseURL, i*50))
	}
	return out
}

// MangaRankingURLs is the manga ranking, fifty entries a page from 0. 1700
// pages (the default) clears the whole ranking; fewer take the popular end.
func MangaRankingURLs(pages int) []string {
	if pages <= 0 {
		pages = 1700
	}
	out := make([]string, 0, pages)
	for i := 0; i < pages; i++ {
		out = append(out, fmt.Sprintf("%s/topmanga.php?limit=%d", BaseURL, i*50))
	}
	return out
}

// NewlyAddedURLs is the "just added" search, 21 pages of 50.
func NewlyAddedURLs() []string {
	out := make([]string, 0, 21)
	for i := 0; i <= 20; i++ {
		q := url.Values{}
		q.Set("o", "9")
		q.Set("c[0]", "a")
		q.Set("c[1]", "d")
		q.Set("cv", "2")
		q.Set("w", "1")
		q.Set("show", strconv.Itoa(i*50))
		out = append(out, BaseURL+"/anime.php?"+q.Encode())
	}
	return out
}

// StripQuery drops a URL's query string.
func StripQuery(u string) string {
	if i := strings.Index(u, "?"); i >= 0 {
		return u[:i]
	}
	return u
}

// Absolute resolves a possibly relative MAL href against BaseURL, the way
// the browser's anchor.href did.
func Absolute(href string) string {
	if href == "" {
		return ""
	}
	base, _ := url.Parse(BaseURL + "/")
	ref, err := url.Parse(href)
	if err != nil {
		return href
	}
	return base.ResolveReference(ref).String()
}
