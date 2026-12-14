package field_precedence

import (
	"context"

	"github.com/weeb-vip/anime-scraper-go/internal/db"
)

type FieldPrecedenceRepository struct {
	db *db.DB
}

func NewFieldPrecedenceRepository(database *db.DB) Repository {
	return &FieldPrecedenceRepository{db: database}
}

func (r *FieldPrecedenceRepository) All(ctx context.Context) ([]FieldPrecedence, error) {
	var out []FieldPrecedence
	err := r.db.DB.WithContext(ctx).Order("media_kind, field").Find(&out).Error
	return out, err
}
