package mangaupdates

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Series ids. MangaUpdates moved (2022) from small numeric ids
// (series.html?id=33) to 64-bit ids. The API takes the 64-bit id in decimal
// (GET /v1/series/55099564912); the website writes it in base36 in the URL
// (/series/pb8uwds/one-piece). The old numeric ids are gone: the API answers
// 404 and the website 410 for them (checked 2026-12-13), and nothing maps
// them to the new ids.
//
// We store the decimal id (external_id.source_id, source_record.source_id).

// ErrLegacyID is an old numeric id, which cannot be resolved any more.
var ErrLegacyID = errors.New("mangaupdates: legacy numeric series id (retired, no longer resolvable)")

// ParseID reads a series id in any form we meet and returns the decimal id:
//
//   - the decimal id, "55099564912" (8 digits or more);
//   - the base36 slug, "pb8uwds", or the slug with the name, "pb8uwds/one-piece";
//   - a series URL, "https://www.mangaupdates.com/series/pb8uwds/one-piece";
//   - an old numeric id of up to 6 digits: ErrLegacyID.
//
// Seven digits alone are read as base36 (a slug), not as a decimal id: new
// ids run to 10-11 decimal digits (7 base36 characters) and old ones to 6.
func ParseID(s string) (string, error) {
	s = strings.TrimSpace(s)
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		if id := u.Query().Get("id"); id != "" {
			s = id
		} else {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) < 2 || parts[0] != "series" {
				return "", fmt.Errorf("mangaupdates: %q is not a series URL", s)
			}
			s = parts[1]
		}
	}
	if i := strings.IndexByte(s, '/'); i >= 0 {
		s = s[:i]
	}
	s = strings.ToLower(s)
	if s == "" {
		return "", errors.New("mangaupdates: empty series id")
	}
	if allDigits(s) {
		switch {
		case len(s) <= 6:
			return "", fmt.Errorf("%w: %s", ErrLegacyID, s)
		case len(s) >= 8:
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil || n <= 0 {
				return "", fmt.Errorf("mangaupdates: bad series id %q", s)
			}
			return strconv.FormatInt(n, 10), nil
		}
	}
	n, err := strconv.ParseInt(s, 36, 64)
	if err != nil || n <= 0 {
		return "", fmt.Errorf("mangaupdates: bad series id %q", s)
	}
	return strconv.FormatInt(n, 10), nil
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ParseSlug reads the website's base36 slug ("pb8uwds", or with the name
// after a slash) and returns the decimal id. Unlike ParseID it never reads
// digits as a decimal or legacy id: MangaDex's "mu" links are always slugs.
func ParseSlug(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if i := strings.IndexByte(s, '/'); i >= 0 {
		s = s[:i]
	}
	n, err := strconv.ParseInt(s, 36, 64)
	if s == "" || err != nil || n <= 0 {
		return "", fmt.Errorf("mangaupdates: bad series slug %q", s)
	}
	return strconv.FormatInt(n, 10), nil
}

// Slug is the base36 form of a decimal id, as in the website's URLs.
func Slug(id string) string {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return ""
	}
	return strconv.FormatInt(n, 36)
}
