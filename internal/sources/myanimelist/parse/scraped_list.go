package parse

import "strings"

// MAL renders an absent list as a placeholder rather than omitting it --
// `["None found"," add some"]` in studios -- and splitting on commas without
// trimming leaves `" Inc."` looking like a studio. Cleaning at parse time keeps
// that dirt out of the column.
var scrapedListPlaceholders = map[string]bool{
	"none found": true,
	"add some":   true,
	"none":       true,
	"n/a":        true,
	"unknown":    true,
}

// CleanScrapedList trims each value and drops empties, MAL's placeholders and
// repeats (MAL repeats a credit when someone holds two roles on one work),
// keeping first-seen order. A nil list is an empty one.
func CleanScrapedList(values []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range values {
		v = mangaTrim(v)
		if v == "" || scrapedListPlaceholders[strings.ToLower(v)] || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}
