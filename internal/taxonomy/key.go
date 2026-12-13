package taxonomy

import "strings"

// Source keys (tag_alias.source_key, media_source_tag.source_key), per source:
//
//	myanimelist  "anime:<genre id>" or "manga:<genre id>" -- MAL numbers anime
//	             and manga genres separately (genres, themes and demographics
//	             share the numbering); the id is in the genre link's URL.
//	anilist      "genre:<KeyFor(name)>" for its genres (they have no ids),
//	             "tag:<id>" for its tags.
//	mangadex     "tag:<uuid>" -- the tag's id from /manga/tag, lowercase.
//	mangaupdates "genre:<KeyFor(name)>" -- a series names its genres
//	             without ids ({"genre": "Sci-fi"}); /v1/genres lists them.
//	             MangaUpdates' categories (user-voted, thousands) are not
//	             mapped; "category:<KeyFor(name)>" is reserved for them.
//	kitsu        "category:<id>".
//	others       KeyFor(name), until the source's client defines ids.
//
// KeyFor is the key for a tag the source gives no id for: its name,
// trimmed, inner whitespace collapsed, lowercased.
func KeyFor(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), " "))
}
