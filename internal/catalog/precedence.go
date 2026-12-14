package catalog

import (
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// Field precedence: which source wins each merged field. Design:
// "Multi-source catalog and tag normalisation", Merge.
//
// The lists below are the compiled defaults. The field_precedence table
// (admin-edited through scraper-api) overrides them per kind and field; the
// merger reads it through a PrecedenceCache and uses these lists for any
// field without a valid row. Keep the migration's seed
// (1797177600005_field_precedence) in step with them.
//
// The rules the merger applies with these lists:
//
//  1. A field locked in field_provenance is never overwritten.
//  2. The first source in the field's list with a non-empty value wins; a
//     source lacking the field is skipped. A source not in the list never
//     wins. Nothing is ever cleared: when no source has a value the column is
//     left as it is.
//  3. Values are never blended (no picking the longer synopsis, no averaging).
//  4. A source whose source_record for the title is older than StaleAfter
//     drops to the end of every list (keeping its relative order).
//
// The current anime/work row counts as source "myanimelist" for any column
// with no field_provenance row: everything stored before the catalog existed
// came from scraping MAL. A row value has no fetch time, so it is never stale.
//
// Scores and popularity are never merged into anime/work: each source's
// numbers are on its own scale and stay in its source_record.

const (
	anilist      = taxonomy.SourceAniList
	myanimelist  = taxonomy.SourceMyAnimeList
	kitsu        = taxonomy.SourceKitsu
	mangaupdates = taxonomy.SourceMangaUpdate
)

// StaleAfter is how old a source_record gets before its source is demoted.
const StaleAfter = 90 * 24 * time.Hour

var (
	titlesAndSynopsis = []string{anilist, myanimelist, kitsu}
	datesAndStatus    = []string{anilist, myanimelist}
	episodeCounts     = []string{myanimelist, anilist}
	relations         = []string{anilist, myanimelist}
	mangaPublication  = []string{mangaupdates, myanimelist, anilist}
)

// precedence is the list per field; status differs by kind (an anime's
// airing status vs a manga's publication status).
var precedence = map[taxonomy.MediaKind]map[Field][]string{
	taxonomy.MediaAnime: {
		FieldTitleRomaji: titlesAndSynopsis,
		FieldTitleEn:     titlesAndSynopsis,
		FieldTitleNative: titlesAndSynopsis,
		FieldSynopsis:    titlesAndSynopsis,
		FieldStartDate:   datesAndStatus,
		FieldEndDate:     datesAndStatus,
		FieldStatus:      datesAndStatus,
		FieldEpisodes:    episodeCounts,
		FieldDuration:    episodeCounts,
		FieldSourceWork:  relations,
	},
	taxonomy.MediaWork: {
		FieldTitleRomaji: titlesAndSynopsis,
		FieldTitleEn:     titlesAndSynopsis,
		FieldTitleNative: titlesAndSynopsis,
		FieldSynopsis:    titlesAndSynopsis,
		FieldStartDate:   datesAndStatus,
		FieldEndDate:     datesAndStatus,
		FieldStatus:      mangaPublication,
		FieldChapters:    mangaPublication,
		FieldVolumes:     mangaPublication,
	},
}

// FieldImage has no list: the highest resolution available wins, whatever the
// source (ties keep the current image). These are the nominal widths of what
// each source serves when the record does not say.
var nominalImageWidth = map[string]int{
	// MAL's main picture (cdn.myanimelist.net/images/<kind>/<n>/<id>.jpg).
	myanimelist: 225,
	// AniList: coverImage.extraLarge is ~460px wide, large ~230px.
	anilist: 230,
}

// knownSources is every source that may appear in a kind's lists: the ones
// with a mapping into Record (kitsu has none yet but is in the defaults).
var knownSources = map[taxonomy.MediaKind][]string{
	taxonomy.MediaAnime: {anilist, myanimelist, kitsu},
	taxonomy.MediaWork:  {anilist, myanimelist, kitsu, mangaupdates, taxonomy.SourceMangaDex},
}

// KnownSources is the sources a precedence list for kind may name.
func KnownSources(kind taxonomy.MediaKind) []string {
	return append([]string(nil), knownSources[kind]...)
}

// Precedence is the default source order for a field before stale sources
// are demoted, or nil when the field is not merged for kind (or is
// FieldImage).
func Precedence(kind taxonomy.MediaKind, f Field) []string {
	return precedence[kind][f]
}

// order is the default Precedence with stale sources moved to the end.
func order(kind taxonomy.MediaKind, f Field, stale map[string]bool) []string {
	return demote(Precedence(kind, f), stale)
}

// demote is list with stale sources moved to the end, keeping their
// relative order.
func demote(list []string, stale map[string]bool) []string {
	out := make([]string, 0, len(list))
	var demoted []string
	for _, s := range list {
		if stale[s] {
			demoted = append(demoted, s)
			continue
		}
		out = append(out, s)
	}
	return append(out, demoted...)
}
