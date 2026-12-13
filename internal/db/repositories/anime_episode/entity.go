// Package anime_episode is the anime_episodes table.
package anime_episode

import (
	"context"
	"time"
)

type AnimeEpisode struct {
	ID       string     `gorm:"column:id;primaryKey"`
	AnimeID  string     `gorm:"column:anime_id"`
	Episode  int        `gorm:"column:episode"`
	TitleEn  *string    `gorm:"column:title_en"`
	TitleJp  *string    `gorm:"column:title_jp"`
	Aired    *time.Time `gorm:"column:aired"`
	Synopsis *string    `gorm:"column:synopsis"`
}

func (AnimeEpisode) TableName() string { return "anime_episodes" }

type Repository interface {
	// Upsert matches on (anime_id, episode).
	Upsert(ctx context.Context, in *AnimeEpisode) (*AnimeEpisode, error)
	DeleteByAnimeID(ctx context.Context, animeID string) error
}
