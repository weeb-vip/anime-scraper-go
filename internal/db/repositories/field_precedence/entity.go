// Package field_precedence is the field_precedence table: the admin-edited
// source order per kind and merge field. The merger reads it; scraper-api
// writes it.
package field_precedence

import (
	"context"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
)

// FieldPrecedence is a row of field_precedence. Field is the merge field's
// name (catalog.Field), not a column.
type FieldPrecedence struct {
	MediaKind string          `gorm:"column:media_kind;primaryKey"`
	Field     string          `gorm:"column:field;primaryKey"`
	Sources   types.TextArray `gorm:"column:sources"`
	// DefaultSources is precedence.go's list, kept for scraper-api.
	DefaultSources types.TextArray `gorm:"column:default_sources"`
	UpdatedAt      time.Time       `gorm:"column:updated_at"`
	UpdatedBy      string          `gorm:"column:updated_by"`
}

func (FieldPrecedence) TableName() string { return "field_precedence" }

// Repository is field_precedence's data access.
type Repository interface {
	// All is every row.
	All(ctx context.Context) ([]FieldPrecedence, error)
}
