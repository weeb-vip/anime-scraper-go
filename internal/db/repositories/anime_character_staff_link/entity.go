// Package anime_character_staff_link links characters to their voice actors.
package anime_character_staff_link

import (
	"context"
	"time"
)

type AnimeCharacterStaffLink struct {
	ID              string    `gorm:"column:id;primaryKey"`
	CharacterID     string    `gorm:"column:character_id"`
	StaffID         string    `gorm:"column:staff_id"`
	CharacterName   string    `gorm:"column:character_name"`
	StaffGivenName  string    `gorm:"column:staff_given_name"`
	StaffFamilyName string    `gorm:"column:staff_family_name"`
	CreatedAt       time.Time `gorm:"column:created_at"`
	UpdatedAt       time.Time `gorm:"column:updated_at"`
}

func (AnimeCharacterStaffLink) TableName() string { return "anime_character_staff_link" }

type Repository interface {
	// Upsert matches on (character_id, staff_id).
	Upsert(ctx context.Context, in *AnimeCharacterStaffLink) (*AnimeCharacterStaffLink, error)
}
