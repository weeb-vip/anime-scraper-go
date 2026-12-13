// Package anime_character is the anime_character table: the shared character
// rows every anime and work links to, keyed by MAL character id, plus the
// legacy per-anime rows anime-api still reads by anime_id.
package anime_character

import (
	"context"
	"time"
)

type AnimeCharacter struct {
	ID             string    `gorm:"column:id;primaryKey"`
	MalCharacterID *int      `gorm:"column:mal_character_id"`
	AnimeID        *string   `gorm:"column:anime_id"`
	Name           string    `gorm:"column:name"`
	Image          *string   `gorm:"column:image"`
	Role           string    `gorm:"column:role"`
	Birthday       *string   `gorm:"column:birthday"`
	Zodiac         *string   `gorm:"column:zodiac"`
	Gender         *string   `gorm:"column:gender"`
	Race           *string   `gorm:"column:race"`
	Height         *string   `gorm:"column:height"`
	Weight         *string   `gorm:"column:weight"`
	Title          *string   `gorm:"column:title"`
	MartialStatus  *string   `gorm:"column:martial_status"`
	Summary        *string   `gorm:"column:summary"`
	CreatedAt      time.Time `gorm:"column:created_at"`
	UpdatedAt      time.Time `gorm:"column:updated_at"`
}

func (AnimeCharacter) TableName() string { return "anime_character" }

// Profile is the fields a character's own page fills in. Nil fields are left.
type Profile struct {
	Name    *string
	Image   *string
	Title   *string
	Summary *string
}

type Repository interface {
	FindByMalCharacterID(ctx context.Context, malCharacterID int) (*AnimeCharacter, error)
	// Upsert is the legacy per-anime write, matched on (anime_id, name);
	// in's non-nil fields overwrite the existing row's.
	Upsert(ctx context.Context, in *AnimeCharacter) (*AnimeCharacter, error)
	// UpsertByMalCharacterID writes identity's non-nil fields to the row with
	// this MAL id; onInsert only seeds a new row. Concurrent inserts of the
	// same id merge into the winner (unique violation, then re-read).
	UpsertByMalCharacterID(ctx context.Context, malCharacterID int, identity, onInsert *AnimeCharacter) (*AnimeCharacter, error)
	// ResolveCanonical returns the shared row for a legacy row just written:
	// the row already holding this MAL id, or the legacy row promoted to it.
	ResolveCanonical(ctx context.Context, legacy *AnimeCharacter, malCharacterID *int) (*AnimeCharacter, error)
	// UpdateProfile writes the non-nil profile fields to every row with this
	// MAL id.
	UpdateProfile(ctx context.Context, malCharacterID int, p Profile) error
}
