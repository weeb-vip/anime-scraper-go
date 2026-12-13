// Package field_provenance is the field_provenance table: which source
// supplied each merged column of an anime or work, and which columns an admin
// has locked.
package field_provenance

import (
	"context"
	"time"
)

// FieldProvenance is a row of field_provenance. Field is the column name on
// the anime or work table.
type FieldProvenance struct {
	MediaKind string    `gorm:"column:media_kind;primaryKey"`
	MediaID   string    `gorm:"column:media_id;primaryKey"`
	Field     string    `gorm:"column:field;primaryKey"`
	Source    string    `gorm:"column:source"`
	Locked    bool      `gorm:"column:locked"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

func (FieldProvenance) TableName() string { return "field_provenance" }

// Repository is field_provenance's data access.
type Repository interface {
	ForMedia(ctx context.Context, kind, mediaID string) ([]FieldProvenance, error)
	// Set records source as the field's supplier. A locked row is left as it
	// is; it reports whether a row was written.
	Set(ctx context.Context, kind, mediaID, field, source string) (bool, error)
	// SetMany is Set for several fields of one title (field to source) in
	// one statement; it reports how many rows were written.
	SetMany(ctx context.Context, kind, mediaID string, sources map[string]string) (int, error)
	// SetLocked locks or unlocks a field, creating the row (with source) when
	// there is none.
	SetLocked(ctx context.Context, kind, mediaID, field, source string, locked bool) error
	// ClearSource deletes the title's unlocked rows naming source (its id
	// was retired or removed, so it supplies nothing any more).
	ClearSource(ctx context.Context, kind, mediaID, source string) error
}
