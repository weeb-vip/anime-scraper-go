// Package media_tag is the media_tag table: normalised tags per title,
// derived from media_source_tag and tag_alias by the retag_* SQL functions
// (migration 1797177600001_taxonomy_functions).
package media_tag

import (
	"context"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
)

type MediaTag struct {
	MediaKind string          `gorm:"column:media_kind;primaryKey"`
	MediaID   string          `gorm:"column:media_id;primaryKey"`
	TagID     int64           `gorm:"column:tag_id;primaryKey"`
	Sources   types.TextArray `gorm:"column:sources"`
	Score     float32         `gorm:"column:score"`
	IsSpoiler bool            `gorm:"column:is_spoiler"`
	UpdatedAt time.Time       `gorm:"column:updated_at"`
}

func (MediaTag) TableName() string { return "media_tag" }

type Repository interface {
	FindByMedia(ctx context.Context, kind, mediaID string) ([]MediaTag, error)
	// RetagMedia re-derives one title's rows (retag_media).
	RetagMedia(ctx context.Context, kind, mediaID string) error
	// RetagSourceKey re-derives every title carrying source/key
	// (retag_source_key) and returns how many there were.
	RetagSourceKey(ctx context.Context, source, key string) (int, error)
	// RetagAll re-derives every title (retag_all).
	RetagAll(ctx context.Context) (int, error)
}
