// Package taxonomy is the one tag vocabulary shared by anime and manga: every
// source's tags map through an alias to a canonical tag, or are ignored, or
// wait in the review queue. Design: "Multi-source catalog and tag
// normalisation", Tag taxonomy.
//
// Contract only; the implementation (repositories, loader, derivation) lives
// beside it.
package taxonomy

import (
	"context"
	"time"
)

// MediaKind is what a tag is attached to: anime.id or work.id.
type MediaKind string

const (
	MediaAnime MediaKind = "anime"
	MediaWork  MediaKind = "work"
)

// Category groups tags. Values match the tag_category_check constraint.
type Category string

const (
	CategoryGenre       Category = "genre"
	CategoryTheme       Category = "theme"
	CategoryDemographic Category = "demographic"
	CategorySetting     Category = "setting"
	CategoryContent     Category = "content"
	CategoryFormat      Category = "format"
)

// Source names. Lowercase, stable: they are stored.
const (
	SourceMyAnimeList = "myanimelist"
	SourceAniList     = "anilist"
	SourceKitsu       = "kitsu"
	SourceMangaDex    = "mangadex"
	SourceMangaUpdate = "mangaupdates"
)

// Tag is a canonical tag (table tag).
type Tag struct {
	ID          int64
	Slug        string
	Name        string
	Category    Category
	Description *string
	IsAdult     bool
	ParentID    *int64
}

// SourceTag is one tag as a source states it on one title.
type SourceTag struct {
	Source string
	// Key is the source's id for the tag when it has one (MAL genre id "1",
	// AniList tag id "23"), else the lowercased trimmed name. See KeyFor.
	Key  string
	Name string
	// Rank is 0..100 where the source ranks its tags (AniList), else nil.
	Rank    *int
	Spoiler bool
}

// MediaTag is a normalised tag on a title (table media_tag).
type MediaTag struct {
	TagID   int64
	Sources []string
	Score   float32
	Spoiler bool
}

// Alias maps a source tag to a canonical one (TagID) or ignores it.
type Alias struct {
	Source    string
	SourceKey string
	TagID     *int64
	Ignored   bool
	CreatedBy string
}

// Unmapped is a review-queue entry (table unmapped_tag).
type Unmapped struct {
	Source, SourceKey, Name string
	FirstSeen, LastSeen     time.Time
	SeenCount               int
	ExampleKind             *MediaKind
	ExampleID               *string
}

// Tagger is what scrapers and sources call. Implemented by the taxonomy
// service.
type Tagger interface {
	// SetSourceTags replaces what source said about one title
	// (media_source_tag rows for that source), queues any tag with no alias
	// in unmapped_tag, and re-derives media_tag for the title. Tags from
	// other sources on the title are untouched.
	SetSourceTags(ctx context.Context, kind MediaKind, mediaID, source string, tags []SourceTag) error
}

// Admin is what the review tools call (scraper-api implements the same
// operations in SQL against these tables; this interface is for the Go side).
type Admin interface {
	// MapAlias points source/key at tagID (or ignores it when tagID is nil),
	// removes it from the queue and re-derives media_tag for every title
	// carrying that source tag.
	MapAlias(ctx context.Context, source, key string, tagID *int64, by string) error
	// Retag re-derives media_tag for every title (after a seed load).
	Retag(ctx context.Context) error
}
