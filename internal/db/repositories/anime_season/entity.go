// Package anime_season is the anime_seasons table: which seasons an anime
// aired in.
package anime_season

import (
	"context"
	"time"
)

type Status string

const (
	StatusNew        Status = "new"
	StatusContinuing Status = "continuing"
	StatusFinal      Status = "final"
	StatusUnknown    Status = "unknown"
)

type AnimeSeason struct {
	ID           string    `gorm:"column:id;primaryKey"`
	AnimeID      string    `gorm:"column:anime_id"`
	Season       string    `gorm:"column:season"`
	Status       Status    `gorm:"column:status"`
	EpisodeCount *int      `gorm:"column:episode_count"`
	Notes        *string   `gorm:"column:notes"`
	CreatedAt    time.Time `gorm:"column:created_at"`
	UpdatedAt    time.Time `gorm:"column:updated_at"`
}

func (AnimeSeason) TableName() string { return "anime_seasons" }

type Repository interface {
	// Upsert matches on (anime_id, season); empty fields are left.
	Upsert(ctx context.Context, in *AnimeSeason) (*AnimeSeason, error)
}
