// Package media_source_tag is the media_source_tag table: what each source
// said about each title's tags.
package media_source_tag

import (
	"context"
	"time"
)

type MediaSourceTag struct {
	MediaKind string    `gorm:"column:media_kind;primaryKey"`
	MediaID   string    `gorm:"column:media_id;primaryKey"`
	Source    string    `gorm:"column:source;primaryKey"`
	SourceKey string    `gorm:"column:source_key;primaryKey"`
	Name      string    `gorm:"column:name"`
	Rank      *int16    `gorm:"column:rank"`
	IsSpoiler bool      `gorm:"column:is_spoiler"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

func (MediaSourceTag) TableName() string { return "media_source_tag" }

type Repository interface {
	// Replace makes rows the whole of source's tags on the title: rows for
	// keys not in rows are deleted, the rest upserted. Every row must carry
	// kind, mediaID and source.
	Replace(ctx context.Context, kind, mediaID, source string, rows []MediaSourceTag) error
	FindByMedia(ctx context.Context, kind, mediaID string) ([]MediaSourceTag, error)
}
