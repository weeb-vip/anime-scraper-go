// Package tag_alias is the tag_alias table: a source's tag mapped to a
// canonical tag, or ignored.
package tag_alias

import (
	"context"
	"time"
)

type TagAlias struct {
	ID        int64     `gorm:"column:id;primaryKey"`
	Source    string    `gorm:"column:source"`
	SourceKey string    `gorm:"column:source_key"`
	TagID     *int64    `gorm:"column:tag_id"`
	Ignored   bool      `gorm:"column:ignored"`
	CreatedBy string    `gorm:"column:created_by"`
	CreatedAt time.Time `gorm:"column:created_at"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

func (TagAlias) TableName() string { return "tag_alias" }

type Repository interface {
	// Find returns nil when source/key has no alias.
	Find(ctx context.Context, source, key string) (*TagAlias, error)
	// MissingKeys returns those of keys that have no alias for source, in
	// the order given.
	MissingKeys(ctx context.Context, source string, keys []string) ([]string, error)
	// InsertIfMissing inserts a unless source/key already has an alias,
	// reporting whether it did.
	InsertIfMissing(ctx context.Context, a *TagAlias) (bool, error)
	// Upsert points source/key at a.TagID (or ignores it), whatever it was.
	Upsert(ctx context.Context, a *TagAlias) error
}
