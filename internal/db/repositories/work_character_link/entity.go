// Package work_character_link links shared characters to works.
package work_character_link

import (
	"context"
	"time"
)

type WorkCharacterLink struct {
	ID            string    `gorm:"column:id;primaryKey"`
	WorkID        string    `gorm:"column:work_id"`
	CharacterID   string    `gorm:"column:character_id"`
	CharacterName string    `gorm:"column:character_name"`
	Role          string    `gorm:"column:role"`
	CreatedAt     time.Time `gorm:"column:created_at"`
	UpdatedAt     time.Time `gorm:"column:updated_at"`
}

func (WorkCharacterLink) TableName() string { return "work_character_link" }

type Repository interface {
	// Upsert matches on (work_id, character_id).
	Upsert(ctx context.Context, in *WorkCharacterLink) (*WorkCharacterLink, error)
}
