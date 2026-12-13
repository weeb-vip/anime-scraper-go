// Package work is the work table: manga, light novels and the rest of MAL's
// manga family, one table discriminated by type.
package work

import (
	"context"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
)

type Type string

const (
	TypeManga      Type = "MANGA"
	TypeLightNovel Type = "LIGHT_NOVEL"
	TypeNovel      Type = "NOVEL"
	TypeWebManga   Type = "WEB_MANGA"
	TypeWebNovel   Type = "WEB_NOVEL"
	TypeOneShot    Type = "ONE_SHOT"
	TypeDoujinshi  Type = "DOUJINSHI"
	TypeManhwa     Type = "MANHWA"
	TypeManhua     Type = "MANHUA"
	TypeFourKoma   Type = "FOUR_KOMA"
)

type Work struct {
	ID            string         `gorm:"column:id;primaryKey"`
	MalID         *int           `gorm:"column:mal_id"`
	Type          *Type          `gorm:"column:type"`
	URLSlug       *string        `gorm:"column:url_slug"`
	TitleEn       *string        `gorm:"column:title_en"`
	TitleRomaji   *string        `gorm:"column:title_romaji"`
	TitleJp       *string        `gorm:"column:title_jp"`
	TitleSynonyms types.JSONList `gorm:"column:title_synonyms"`
	Synopsis      *string        `gorm:"column:synopsis"`
	ImageURL      *string        `gorm:"column:image_url"`
	Status        *string        `gorm:"column:status"`
	Volumes       *int           `gorm:"column:volumes"`
	Chapters      *int           `gorm:"column:chapters"`
	PublishedFrom *time.Time     `gorm:"column:published_from"`
	PublishedTo   *time.Time     `gorm:"column:published_to"`
	Demographic   *string        `gorm:"column:demographic"`
	Serialization *string        `gorm:"column:serialization"`
	Authors       types.JSONList `gorm:"column:authors"`
	Score         *float64       `gorm:"column:score"`
	Ranking       *int           `gorm:"column:ranking"`
	Members       *int           `gorm:"column:members"`
	Favorites     *int           `gorm:"column:favorites"`
	CreatedAt     time.Time      `gorm:"column:created_at"`
	UpdatedAt     time.Time      `gorm:"column:updated_at"`
}

func (Work) TableName() string { return "work" }

type Repository interface {
	FindByID(ctx context.Context, id string) (*Work, error)
	// Delete removes a work row (only the row: callers drop rows nothing
	// refers to yet).
	Delete(ctx context.Context, id string) error
	FindByMalID(ctx context.Context, malID int) (*Work, error)
	FindAllByType(ctx context.Context, t Type) ([]Work, error)
	// Upsert is keyed on in.ID when that row exists, else on mal_id; nil
	// fields are left, and skipOnUpdate columns are not written to an
	// existing row. Authors and synonyms are cleaned of MAL's placeholders on
	// the way in.
	Upsert(ctx context.Context, in *Work, skipOnUpdate ...string) (*Work, error)
	// Insert writes a new row with a fresh id; nil fields take the defaults.
	// When another work holds the mal_id the error wraps ErrMalIDTaken.
	Insert(ctx context.Context, in *Work) (*Work, error)
	// UpdateColumns sets exactly cols on the row (and moves updated_at).
	UpdateColumns(ctx context.Context, id string, cols map[string]any) error
	// Update writes the work's non-nil fields to the row in.ID, except skip
	// columns, as Upsert updates one; never inserts: a row that no longer
	// exists is rowsql.ErrRowGone.
	Update(ctx context.Context, in *Work, skip ...string) (*Work, error)
	// ClaimMalID gives the work mal_id unless another work holds it
	// (unique): then heldBy names that work and nothing is written, also
	// when it is taken in a race (a unique violation on the index).
	ClaimMalID(ctx context.Context, id string, malID int) (heldBy string, err error)
}
