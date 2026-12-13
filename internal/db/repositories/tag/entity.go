// Package tag is the tag table: the canonical tag vocabulary.
package tag

import (
	"context"
	"time"
)

type Tag struct {
	ID          int64     `gorm:"column:id;primaryKey"`
	Slug        string    `gorm:"column:slug"`
	Name        string    `gorm:"column:name"`
	Category    string    `gorm:"column:category"`
	Description *string   `gorm:"column:description"`
	IsAdult     bool      `gorm:"column:is_adult"`
	ParentID    *int64    `gorm:"column:parent_id"`
	CreatedAt   time.Time `gorm:"column:created_at"`
	UpdatedAt   time.Time `gorm:"column:updated_at"`
}

func (Tag) TableName() string { return "tag" }

type Repository interface {
	FindAll(ctx context.Context) ([]Tag, error)
	// FindBySlug returns nil when there is no such tag.
	FindBySlug(ctx context.Context, slug string) (*Tag, error)
	// InsertIfMissing inserts t unless a tag with its slug exists, which is
	// left as it is. It returns the id of the row now holding the slug and
	// whether this call inserted it.
	InsertIfMissing(ctx context.Context, t *Tag) (id int64, inserted bool, err error)
	SetParent(ctx context.Context, id, parentID int64) error
}
