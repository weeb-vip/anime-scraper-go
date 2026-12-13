package myanimelist

// MAL's genre index: the genres, explicit genres, themes and demographics
// listed on https://myanimelist.net/anime.php and /manga.php, as of
// 2026-12-13. genres_test.go checks the tables below against the saved
// copies in parse/testdata/{anime,manga}-genres-index.html; when MAL adds a
// genre, refresh those fixtures and these tables together.

import (
	"strconv"
	"strings"

	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// GenreSection is the index section a MAL genre is listed under.
type GenreSection string

const (
	SectionGenre         GenreSection = "genre"
	SectionExplicitGenre GenreSection = "explicit genre"
	SectionTheme         GenreSection = "theme"
	SectionDemographic   GenreSection = "demographic"
)

// Genre is one entry of MAL's genre index. Genres, themes and demographics
// share one id space per kind, and anime and manga number separately
// (Seinen is anime 42 but manga 41).
type Genre struct {
	ID      int
	Name    string
	Section GenreSection
}

// Genres is MAL's genre index for anime (MediaAnime) or manga (MediaWork).
func Genres(kind taxonomy.MediaKind) []Genre {
	if kind == taxonomy.MediaWork {
		return mangaGenres
	}
	return animeGenres
}

var (
	animeGenreByName = genreIndex(animeGenres)
	mangaGenreByName = genreIndex(mangaGenres)
)

func genreIndex(gs []Genre) map[string]Genre {
	m := make(map[string]Genre, len(gs))
	for _, g := range gs {
		m[taxonomy.KeyFor(g.Name)] = g
	}
	return m
}

// GenreKey is the MAL source key ("anime:1", "manga:41") for a genre, theme
// or demographic name, matched case-insensitively with whitespace
// normalised. ok is false for a name not in the index.
func GenreKey(kind taxonomy.MediaKind, name string) (key string, ok bool) {
	byName, prefix := animeGenreByName, "anime:"
	if kind == taxonomy.MediaWork {
		byName, prefix = mangaGenreByName, "manga:"
	}
	g, ok := byName[taxonomy.KeyFor(name)]
	if !ok {
		return "", false
	}
	return prefix + strconv.Itoa(g.ID), true
}

// SourceTagsForNames turns stored genre names (anime.genres) into MAL
// source tags. A name not in the index keeps Key = taxonomy.KeyFor(name),
// so it lands in the review queue rather than being dropped; unknown lists
// those names. Blank and repeated names are skipped.
func SourceTagsForNames(kind taxonomy.MediaKind, names []string) (tags []taxonomy.SourceTag, unknown []string) {
	tags = []taxonomy.SourceTag{}
	seen := map[string]bool{}
	for _, raw := range names {
		name := strings.Join(strings.Fields(raw), " ")
		if name == "" {
			continue
		}
		key, known := GenreKey(kind, name)
		if !known {
			// The Node scraper stored some genres twice over ("ActionAction")
			// before its parser halved them; the live parser does that too.
			if half, ok := doubledName(name); ok {
				if k, ok := GenreKey(kind, half); ok {
					name, key, known = half, k, true
				}
			}
		}
		if !known {
			key = taxonomy.KeyFor(name)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		if !known {
			unknown = append(unknown, name)
		}
		tags = append(tags, taxonomy.SourceTag{Source: taxonomy.SourceMyAnimeList, Key: key, Name: name})
	}
	return tags, unknown
}

var animeGenres = []Genre{
	// Genres
	{1, "Action", SectionGenre},
	{2, "Adventure", SectionGenre},
	{5, "Avant Garde", SectionGenre},
	{46, "Award Winning", SectionGenre},
	{28, "Boys Love", SectionGenre},
	{4, "Comedy", SectionGenre},
	{8, "Drama", SectionGenre},
	{10, "Fantasy", SectionGenre},
	{26, "Girls Love", SectionGenre},
	{47, "Gourmet", SectionGenre},
	{14, "Horror", SectionGenre},
	{7, "Mystery", SectionGenre},
	{22, "Romance", SectionGenre},
	{24, "Sci-Fi", SectionGenre},
	{36, "Slice of Life", SectionGenre},
	{30, "Sports", SectionGenre},
	{37, "Supernatural", SectionGenre},
	{41, "Suspense", SectionGenre},
	// Explicit Genres
	{9, "Ecchi", SectionExplicitGenre},
	{49, "Erotica", SectionExplicitGenre},
	{12, "Hentai", SectionExplicitGenre},
	// Themes
	{50, "Adult Cast", SectionTheme},
	{51, "Anthropomorphic", SectionTheme},
	{52, "CGDCT", SectionTheme},
	{53, "Childcare", SectionTheme},
	{54, "Combat Sports", SectionTheme},
	{81, "Crossdressing", SectionTheme},
	{55, "Delinquents", SectionTheme},
	{39, "Detective", SectionTheme},
	{56, "Educational", SectionTheme},
	{57, "Gag Humor", SectionTheme},
	{58, "Gore", SectionTheme},
	{35, "Harem", SectionTheme},
	{59, "High Stakes Game", SectionTheme},
	{13, "Historical", SectionTheme},
	{60, "Idols (Female)", SectionTheme},
	{61, "Idols (Male)", SectionTheme},
	{62, "Isekai", SectionTheme},
	{63, "Iyashikei", SectionTheme},
	{64, "Love Polygon", SectionTheme},
	{74, "Love Status Quo", SectionTheme},
	{65, "Magical Sex Shift", SectionTheme},
	{66, "Mahou Shoujo", SectionTheme},
	{17, "Martial Arts", SectionTheme},
	{18, "Mecha", SectionTheme},
	{67, "Medical", SectionTheme},
	{38, "Military", SectionTheme},
	{19, "Music", SectionTheme},
	{6, "Mythology", SectionTheme},
	{68, "Organized Crime", SectionTheme},
	{69, "Otaku Culture", SectionTheme},
	{20, "Parody", SectionTheme},
	{70, "Performing Arts", SectionTheme},
	{71, "Pets", SectionTheme},
	{40, "Psychological", SectionTheme},
	{3, "Racing", SectionTheme},
	{72, "Reincarnation", SectionTheme},
	{73, "Reverse Harem", SectionTheme},
	{21, "Samurai", SectionTheme},
	{23, "School", SectionTheme},
	{75, "Showbiz", SectionTheme},
	{29, "Space", SectionTheme},
	{11, "Strategy Game", SectionTheme},
	{31, "Super Power", SectionTheme},
	{76, "Survival", SectionTheme},
	{77, "Team Sports", SectionTheme},
	{78, "Time Travel", SectionTheme},
	{82, "Urban Fantasy", SectionTheme},
	{32, "Vampire", SectionTheme},
	{79, "Video Game", SectionTheme},
	{83, "Villainess", SectionTheme},
	{80, "Visual Arts", SectionTheme},
	{48, "Workplace", SectionTheme},
	// Demographics
	{43, "Josei", SectionDemographic},
	{15, "Kids", SectionDemographic},
	{42, "Seinen", SectionDemographic},
	{25, "Shoujo", SectionDemographic},
	{27, "Shounen", SectionDemographic},
}

var mangaGenres = []Genre{
	// Genres
	{1, "Action", SectionGenre},
	{2, "Adventure", SectionGenre},
	{5, "Avant Garde", SectionGenre},
	{46, "Award Winning", SectionGenre},
	{28, "Boys Love", SectionGenre},
	{4, "Comedy", SectionGenre},
	{8, "Drama", SectionGenre},
	{10, "Fantasy", SectionGenre},
	{26, "Girls Love", SectionGenre},
	{47, "Gourmet", SectionGenre},
	{14, "Horror", SectionGenre},
	{7, "Mystery", SectionGenre},
	{22, "Romance", SectionGenre},
	{24, "Sci-Fi", SectionGenre},
	{36, "Slice of Life", SectionGenre},
	{30, "Sports", SectionGenre},
	{37, "Supernatural", SectionGenre},
	{45, "Suspense", SectionGenre},
	// Explicit Genres
	{9, "Ecchi", SectionExplicitGenre},
	{49, "Erotica", SectionExplicitGenre},
	{12, "Hentai", SectionExplicitGenre},
	// Themes
	{50, "Adult Cast", SectionTheme},
	{51, "Anthropomorphic", SectionTheme},
	{52, "CGDCT", SectionTheme},
	{53, "Childcare", SectionTheme},
	{54, "Combat Sports", SectionTheme},
	{44, "Crossdressing", SectionTheme},
	{55, "Delinquents", SectionTheme},
	{39, "Detective", SectionTheme},
	{56, "Educational", SectionTheme},
	{57, "Gag Humor", SectionTheme},
	{58, "Gore", SectionTheme},
	{35, "Harem", SectionTheme},
	{59, "High Stakes Game", SectionTheme},
	{13, "Historical", SectionTheme},
	{60, "Idols (Female)", SectionTheme},
	{61, "Idols (Male)", SectionTheme},
	{62, "Isekai", SectionTheme},
	{63, "Iyashikei", SectionTheme},
	{64, "Love Polygon", SectionTheme},
	{75, "Love Status Quo", SectionTheme},
	{65, "Magical Sex Shift", SectionTheme},
	{66, "Mahou Shoujo", SectionTheme},
	{17, "Martial Arts", SectionTheme},
	{18, "Mecha", SectionTheme},
	{67, "Medical", SectionTheme},
	{68, "Memoir", SectionTheme},
	{38, "Military", SectionTheme},
	{19, "Music", SectionTheme},
	{6, "Mythology", SectionTheme},
	{69, "Organized Crime", SectionTheme},
	{70, "Otaku Culture", SectionTheme},
	{20, "Parody", SectionTheme},
	{71, "Performing Arts", SectionTheme},
	{72, "Pets", SectionTheme},
	{40, "Psychological", SectionTheme},
	{3, "Racing", SectionTheme},
	{73, "Reincarnation", SectionTheme},
	{74, "Reverse Harem", SectionTheme},
	{21, "Samurai", SectionTheme},
	{23, "School", SectionTheme},
	{76, "Showbiz", SectionTheme},
	{29, "Space", SectionTheme},
	{11, "Strategy Game", SectionTheme},
	{31, "Super Power", SectionTheme},
	{77, "Survival", SectionTheme},
	{78, "Team Sports", SectionTheme},
	{79, "Time Travel", SectionTheme},
	{83, "Urban Fantasy", SectionTheme},
	{32, "Vampire", SectionTheme},
	{80, "Video Game", SectionTheme},
	{81, "Villainess", SectionTheme},
	{82, "Visual Arts", SectionTheme},
	{48, "Workplace", SectionTheme},
	// Demographics
	{42, "Josei", SectionDemographic},
	{15, "Kids", SectionDemographic},
	{41, "Seinen", SectionDemographic},
	{25, "Shoujo", SectionDemographic},
	{27, "Shounen", SectionDemographic},
}

// doubledName is the first half of a name that is the same string twice.
func doubledName(name string) (string, bool) {
	if len(name) < 2 || len(name)%2 != 0 {
		return "", false
	}
	half := name[:len(name)/2]
	if half != name[len(name)/2:] {
		return "", false
	}
	return half, true
}
