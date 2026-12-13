package media_tag

import (
	"context"

	"github.com/weeb-vip/anime-scraper-go/internal/db"
)

type MediaTagRepository struct {
	db *db.DB
}

func NewMediaTagRepository(database *db.DB) Repository {
	return &MediaTagRepository{db: database}
}

func (r *MediaTagRepository) FindByMedia(ctx context.Context, kind, mediaID string) ([]MediaTag, error) {
	var out []MediaTag
	err := r.db.DB.WithContext(ctx).Where("media_kind = ? AND media_id = ?", kind, mediaID).
		Order("tag_id").Find(&out).Error
	return out, err
}

func (r *MediaTagRepository) RetagMedia(ctx context.Context, kind, mediaID string) error {
	return r.db.DB.WithContext(ctx).Exec(`SELECT retag_media(?, ?::uuid)`, kind, mediaID).Error
}

func (r *MediaTagRepository) RetagSourceKey(ctx context.Context, source, key string) (int, error) {
	var n int
	err := r.db.DB.WithContext(ctx).Raw(`SELECT retag_source_key(?, ?)`, source, key).Row().Scan(&n)
	return n, err
}

func (r *MediaTagRepository) RetagAll(ctx context.Context) (int, error) {
	var n int
	err := r.db.DB.WithContext(ctx).Raw(`SELECT retag_all()`).Row().Scan(&n)
	return n, err
}
