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
}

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
	// SourceIDs is every id of source matched to one of our titles of kind,
	// least recently tried (checked_at, never first) first; limit 0 is all
	// of them.
	SourceIDs(ctx context.Context, kind, source string, limit int) ([]string, error)
	// Touch sets checked_at to now: a sync tried the id, whatever came of it.
	Touch(ctx context.Context, kind, source, sourceID string) error
	// Delete removes the row; it reports whether there was one.
	Delete(ctx context.Context, kind, source, sourceID string) (bool, error)
	// RepointOrphaned moves the (kind, source, source_id) row to in.MediaID
	// only when the title it names no longer exists (deleted by
	// deduplicate); a row naming a live title is left. It reports whether
	// it moved the row.
	RepointOrphaned(ctx context.Context, in *ExternalID) (bool, error)
}
