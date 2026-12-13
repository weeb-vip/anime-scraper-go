// Package anime_character_anime_link links shared characters to anime, with
// the character's role in each.
package anime_character_anime_link

import (
	"context"
	"time"
)

type AnimeCharacterAnimeLink struct {
	ID            string    `gorm:"column:id;primaryKey"`
	AnimeID       string    `gorm:"column:anime_id"`
	CharacterID   string    `gorm:"column:character_id"`
	CharacterName string    `gorm:"column:character_name"`
	Role          string    `gorm:"column:role"`
	CreatedAt     time.Time `gorm:"column:created_at"`
	UpdatedAt     time.Time `gorm:"column:updated_at"`
}

func (AnimeCharacterAnimeLink) TableName() string { return "anime_character_anime_link" }

type Repository interface {
	// Upsert matches on (anime_id, character_id).
	Upsert(ctx context.Context, in *AnimeCharacterAnimeLink) (*AnimeCharacterAnimeLink, error)
	RemoveLink(ctx context.Context, animeID, characterID string) error
}
