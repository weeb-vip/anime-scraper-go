package progress

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Data is a queued payload: the url plus whatever the handler needs, e.g. the
// anime id a cast page belongs to. The same shape the Node scraper queued.
type Data map[string]any

// URLData is the payload for a bare URL.
func URLData(u string) Data { return Data{"url": u} }

// String returns d[key] when it is a string, or "".
func (d Data) String(key string) string {
	if d == nil {
		return ""
	}
	s, _ := d[key].(string)
	return s
}

// URL is d["url"].
func (d Data) URL() string { return d.String("url") }

// Type is d["type"], the handler tag.
func (d Data) Type() string { return d.String("type") }

// Int returns d[key] as an int when it is a number (or a numeric string).
func (d Data) Int(key string) (int, bool) {
	switch v := d[key].(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	case string:
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			return n, true
		}
	}
	return 0, false
}

// IDString returns d["id"] as a string, whatever it was queued as.
func (d Data) IDString() string {
	switch v := d["id"].(type) {
	case string:
		return v
	case nil:
		return ""
	default:
		return fmt.Sprint(v)
	}
}

// Clone returns a shallow copy.
func (d Data) Clone() Data {
	out := make(Data, len(d))
	for k, v := range d {
		out[k] = v
	}
	return out
}

var typeKinds = map[string]Kind{
	"characters_staff": KindCast,
	"manga_characters": KindMangaCast,
	"manga":            KindManga,
	"episodes":         KindEpisodes,
	"character":        KindCharacter,
	"voice_actor":      KindPerson,
	"anilist":          KindAniList,
	"mangadex":         KindMangaDex,
	"mangaupdates":     KindMangaUpdates,
}

// syncKinds are the titles a catalog sync reports: their item id is the
// source's own id (kind:id), whatever the URL looks like.
var syncKinds = map[Kind]bool{KindAniList: true, KindMangaDex: true, KindMangaUpdates: true}

var kindNouns = map[Kind]string{
	KindSeason:       "season page",
	KindAnime:        "anime",
	KindCast:         "cast list",
	KindEpisodes:     "episode list",
	KindCharacter:    "character",
	KindPerson:       "voice actor",
	KindManga:        "manga",
	KindMangaCast:    "manga cast list",
	KindListing:      "listing page",
	KindAniList:      "AniList title",
	KindMangaDex:     "MangaDex title",
	KindMangaUpdates: "MangaUpdates series",
	KindPage:         "page",
}

var (
	reSeasonURL    = regexp.MustCompile(`/anime/season/`)
	reListingURL   = regexp.MustCompile(`/(topanime|topmanga|anime|manga)\.php`)
	reCharacterURL = regexp.MustCompile(`/character/\d+`)
	rePersonURL    = regexp.MustCompile(`/people/\d+`)
	reMangaURL     = regexp.MustCompile(`/manga/\d+`)
	reAnimeURL     = regexp.MustCompile(`/anime/\d+`)
	reMalID        = regexp.MustCompile(`/(?:anime|manga|character|people)/(\d+)`)
	reTitleSlug    = regexp.MustCompile(`/(?:anime|manga|character|people)/\d+/([^/?#]+)`)
	reSeasonYear   = regexp.MustCompile(`^([A-Z]+)_(\d{4})$`)
	reSeasonPath   = regexp.MustCompile(`season/(\d{4})/(\w+)`)
)

// DescribeItem is "anime \"Title\" (url)", or "anime url" without a label.
func DescribeItem(kind Kind, label, u string) string {
	noun := kindNouns[kind]
	if noun == "" {
		noun = string(kind)
	}
	if label != "" && label != u {
		return noun + " \"" + label + "\" (" + u + ")"
	}
	return noun + " " + u
}

// ClassifyItem works out what kind of page a payload is, from its type tag or
// its URL.
func ClassifyItem(d Data) Kind {
	if k, ok := typeKinds[d.Type()]; ok {
		return k
	}
	u := d.URL()
	switch {
	case reSeasonURL.MatchString(u):
		return KindSeason
	case reListingURL.MatchString(u):
		return KindListing
	case reCharacterURL.MatchString(u):
		return KindCharacter
	case rePersonURL.MatchString(u):
		return KindPerson
	case reMangaURL.MatchString(u):
		return KindManga
	case reAnimeURL.MatchString(u):
		return KindAnime
	}
	return KindPage
}

// MalIDFromURL is the numeric id in a MAL anime/manga/character/people URL.
func MalIDFromURL(u string) string {
	if m := reMalID.FindStringSubmatch(u); m != nil {
		return m[1]
	}
	return ""
}

// TitleFromURL turns ".../anime/5114/Fullmetal_Alchemist__Brotherhood" into
// "Fullmetal Alchemist: Brotherhood"-ish.
func TitleFromURL(u string) string {
	m := reTitleSlug.FindStringSubmatch(u)
	if m == nil {
		return ""
	}
	slug, err := url.PathUnescape(m[1])
	if err != nil {
		slug = m[1]
	}
	title := strings.ReplaceAll(slug, "__", ": ")
	title = strings.ReplaceAll(title, "_", " ")
	return strings.TrimSpace(title)
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func seasonLabel(d Data, u string) string {
	if m := reSeasonYear.FindStringSubmatch(d.String("seasonYear")); m != nil {
		return fmt.Sprintf("%s %s season page", m[1][:1]+strings.ToLower(m[1][1:]), m[2])
	}
	if m := reSeasonPath.FindStringSubmatch(u); m != nil {
		return fmt.Sprintf("%s %s season page", capitalize(m[2]), m[1])
	}
	return "Season page"
}

// LabelFor is a human label for an item, from what was queued with it.
func LabelFor(kind Kind, d Data, parentLabel string) string {
	u := d.URL()
	pick := func(keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(d.String(k)); v != "" {
				return v
			}
		}
		return ""
	}
	orURL := func(s string) string {
		if s != "" {
			return s
		}
		if t := TitleFromURL(u); t != "" {
			return t
		}
		return u
	}

	switch kind {
	case KindSeason:
		return seasonLabel(d, u)
	case KindCast, KindEpisodes, KindMangaCast:
		// Listed under their anime or manga, so its title is the useful label.
		return orURL(parentLabel)
	case KindPerson:
		var parts []string
		if f := pick("familyName"); f != "" {
			parts = append(parts, f)
		}
		if g := pick("givenName"); g != "" {
			parts = append(parts, g)
		}
		return orURL(strings.Join(parts, ", "))
	case KindCharacter:
		return orURL(pick("characterName", "name"))
	default:
		return orURL(pick("title", "name"))
	}
}

var (
	reTimeout  = regexp.MustCompile(`(?i)timeout|timed out|deadline exceeded`)
	reSession  = regexp.MustCompile(`(?i)target closed|session closed|protocol error|page has been closed|detached|browser has disconnected|page closed|context canceled`)
	reDatabase = regexp.MustCompile(`(?i)QueryFailedError|duplicate key|violates|relation .* does not exist|ECONNREFUSED|connection terminated|connection refused|SQLSTATE`)
	reParse    = regexp.MustCompile(`(?i)no english or japanese title|no title of any kind|cannot read propert|is not a function|is undefined|is null|unexpected|nil pointer`)
)

// ClassifyError sorts an error message into a few buckets the admin panel
// can group by.
func ClassifyError(message string) FailureClass {
	switch {
	case reTimeout.MatchString(message):
		return FailureTimeout
	case reSession.MatchString(message):
		return FailureSession
	case reDatabase.MatchString(message):
		return FailureDatabase
	case reParse.MatchString(message):
		return FailureParse
	}
	return FailureOther
}

// PlainData keeps only plain values (strings, numbers, booleans, null), so the
// payload can be stored and queued again later.
func PlainData(d Data) map[string]any {
	out := map[string]any{}
	for k, v := range d {
		switch v.(type) {
		case nil, string, bool, int, int32, int64, float32, float64:
			out[k] = v
		}
	}
	return out
}
