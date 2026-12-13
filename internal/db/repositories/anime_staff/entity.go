// Package anime_staff is the anime_staff table: voice actors.
package anime_staff

import (
	"context"
	"time"
)

type AnimeStaff struct {
	ID         string    `gorm:"column:id;primaryKey"`
	GivenName  string    `gorm:"column:given_name"`
	FamilyName string    `gorm:"column:family_name"`
	Image      *string   `gorm:"column:image"`
	Birthday   *string   `gorm:"column:birthday"`
	BirthPlace *string   `gorm:"column:birth_place"`
	BloodType  *string   `gorm:"column:blood_type"`
	Hobbies    *string   `gorm:"column:hobbies"`
	Summary    *string   `gorm:"column:summary"`
	Language   *string   `gorm:"column:language"`
	CreatedAt  time.Time `gorm:"column:created_at"`
	UpdatedAt  time.Time `gorm:"column:updated_at"`
}

func (AnimeStaff) TableName() string { return "anime_staff" }

type Repository interface {
	// Upsert matches on (given_name, family_name); in's non-nil fields win.
	Upsert(ctx context.Context, in *AnimeStaff) (*AnimeStaff, error)
}
