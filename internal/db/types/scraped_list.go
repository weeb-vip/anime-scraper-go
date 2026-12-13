package types

import (
	"strings"
	"unicode"
)

// placeholders are what MAL renders in place of an absent list ("None found,
// add some") and similar non-values. Compared case-insensitively.
var placeholders = map[string]struct{}{
	"none found": {},
	"add some":   {},
	"none":       {},
	"n/a":        {},
	"unknown":    {},
}

// CleanScrapedList trims every value, drops empties and MAL's placeholders,
// and removes repeats keeping the first occurrence. A nil list comes back
// empty, never nil. Port of the Node scraper's cleanScrapedList.
//
// A copy of internal/sources/myanimelist/parse.CleanScrapedList, kept here so
// the db layer does not depend on the parser.
func CleanScrapedList(values []string) []string {
	out := []string{}
	seen := map[string]struct{}{}
	for _, v := range values {
		// JS String.prototype.trim: Unicode white space plus the BOM.
		v = strings.TrimFunc(v, func(r rune) bool { return unicode.IsSpace(r) || r == '\uFEFF' })
		if v == "" {
			continue
		}
		if _, ok := placeholders[strings.ToLower(v)]; ok {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}
