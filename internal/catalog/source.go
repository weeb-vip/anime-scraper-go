// Package catalog is the multi-source layer: sources fetch titles into
// source_record, records are matched to our ids through external_id, and a
// merge step builds anime and work rows field by field. Design:
// "Multi-source catalog and tag normalisation", Architecture.
//
// Contract only; the registry, matcher and merger live beside it.
package catalog

import (
	"context"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// Ref names one title in one source.
type Ref struct {
	Kind     taxonomy.MediaKind
	Source   string
	SourceID string
}

// RateLimit is a source's request budget across all workers.
type RateLimit struct {
	PerMinute int
	Burst     int
}

// DiscoverQuery asks a source which titles to fetch.
type DiscoverQuery struct {
	Kind taxonomy.MediaKind
	// Season like "WINTER_2027"; empty for none.
	Season string
	// UpdatedSince asks for titles the source changed after this time.
	UpdatedSince *time.Time
	// All asks for every title the source has.
	All bool
	// Year asks for the titles that started in that year; 0 for none.
	Year int
	// MalIDs asks for the titles the source cross-references to these
	// MyAnimeList ids.
	MalIDs []int
	// Limit caps the refs returned; 0 = the source's default.
	Limit int
	// Expect, when set, hears how many titles the discovery expects in all,
	// as far as the source can say (AniList's query totals); more is true
	// while that can still grow, n then being a floor. A source that cannot
	// say never calls it. The Syncer sets it (see ExpectProgress).
	Expect func(n int, more bool)
}

// Source is one website or API.
type Source interface {
	Name() string
	Kinds() []taxonomy.MediaKind
	Limits() RateLimit
	Fetch(ctx context.Context, ref Ref) (*Record, error)
	Discover(ctx context.Context, q DiscoverQuery) ([]Ref, error)
}

// Title is one title form.
type Title struct {
	// Lang: "romaji", "en", "ja" (native), "synonym".
	Lang string
	Text string
}

// Date is a possibly partial date: Month and Day are 0 when unknown.
type Date struct{ Year, Month, Day int }

// Relation is a link to another title, in this or another source.
type Relation struct {
	// Type: "sequel", "prequel", "adaptation", "source", "side_story", ...
	Type string
	Ref  Ref
}

// Record is a source's answer mapped to the shared shape. Nil or empty means
// the source does not say; merge skips it.
type Record struct {
	Ref         Ref
	URL         string
	Titles      []Title
	Synopsis    *string
	Format      *string // TV, MOVIE, OVA, ONA, SPECIAL, MUSIC, MANGA, NOVEL, ONE_SHOT, ...
	Status      *string // FINISHED, RELEASING, NOT_YET_RELEASED, CANCELLED, HIATUS
	StartDate   *Date
	EndDate     *Date
	Episodes    *int
	DurationMin *int
	Chapters    *int
	Volumes     *int
	ImageURL    *string
	ImageWidth  *int
	Score       *float64 // the source's own scale, kept per source
	Popularity  *int
	Tags        []taxonomy.SourceTag
	// CrossRefs are this title's ids in other sources (AniList's idMal).
	CrossRefs []Ref
	Relations []Relation
}
