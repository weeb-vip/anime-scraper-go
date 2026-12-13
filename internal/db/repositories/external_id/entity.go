// Package external_id is the external_id table: one row per (our title,
// source, the source's id for it).
package external_id

import (
	"context"
	"time"
)

// How a row was matched (column matched_by).
const (
	// MatchedSource: the row is the source's own record of the title.
	MatchedSource = "source"
	// MatchedCrossRef: another source named this id for the title (AniList's
	// idMal).
	MatchedCrossRef = "crossref"
)

// ExternalID is a row of external_id.
type ExternalID struct {
	MediaKind string    `gorm:"column:media_kind;primaryKey"`
	Source    string    `gorm:"column:source;primaryKey"`
	SourceID  string    `gorm:"column:source_id;primaryKey"`
	MediaID   string    `gorm:"column:media_id"`
	URL       *string   `gorm:"column:url"`
	MatchedBy string    `gorm:"column:matched_by"`
	CreatedAt time.Time `gorm:"column:created_at"`
	// CheckedAt is when a sync last tried this id (nil: never).
	CheckedAt *time.Time `gorm:"column:checked_at"`
	// GoneCount is the source's "no such id" answers in a row; GoneAt the
	// last one. A successful fetch resets both.
	GoneCount int        `gorm:"column:gone_count"`
	GoneAt    *time.Time `gorm:"column:gone_at"`
	// RetiredAt is set once the id is retired as gone: the row stays (so
	// nothing links the id again) but is not synced and does not match.
	RetiredAt *time.Time `gorm:"column:retired_at"`
}

// Retired says the row was retired as gone at its source.
func (e *ExternalID) Retired() bool { return e != nil && e.RetiredAt != nil }

func (ExternalID) TableName() string { return "external_id" }

// Repository is external_id's data access.
type Repository interface {
	// Find is the row for one source id, or nil.
	Find(ctx context.Context, kind, source, sourceID string) (*ExternalID, error)
	// ForMedia is every source id of one of our titles.
	ForMedia(ctx context.Context, kind, mediaID string) ([]ExternalID, error)
	// Insert adds the row unless (kind, source, source_id) is already there;
	// an existing row is never repointed. It reports whether it inserted.
	Insert(ctx context.Context, in *ExternalID) (bool, error)
	// SourceIDs is every id of source matched to one of our titles of kind
	// that still exists, not retired, least recently tried (checked_at,
	// never first) first; limit 0 is all of them.
	SourceIDs(ctx context.Context, kind, source string, limit int) ([]string, error)
	// Touch sets checked_at to now: a sync tried the id, whatever came of
	// it. fetched (the source answered with the title) also resets the
	// gone count.
	Touch(ctx context.Context, kind, source, sourceID string, fetched bool) error
	// MarkGone counts one more "no such id" answer and returns the count.
	MarkGone(ctx context.Context, kind, source, sourceID string) (int, error)
	// Retire marks the row retired (soft: the row stays).
	Retire(ctx context.Context, kind, source, sourceID string) error
	// Rekey moves the row from one source id to another (a merged series),
	// unless a row for the new id exists; it reports whether it moved it.
	Rekey(ctx context.Context, kind, source, from, to string) (bool, error)
	// Delete removes the row; it reports whether there was one.
	Delete(ctx context.Context, kind, source, sourceID string) (bool, error)
	// RepointOrphaned moves the (kind, source, source_id) row to in.MediaID
	// only when the title it names no longer exists (deleted by
	// deduplicate); a row naming a live title is left. It reports whether
	// it moved the row.
	RepointOrphaned(ctx context.Context, in *ExternalID) (bool, error)
	// MalIDs is the distinct mal_id of our titles of kind, ascending. When
	// unmatchedBy is set, only of titles with no row from that source.
	MalIDs(ctx context.Context, kind, unmatchedBy string) ([]int, error)
}
