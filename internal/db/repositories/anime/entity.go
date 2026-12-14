// Package anime is the anime table.
package anime

import (
	"context"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
)

// Anime is a row of anime.
type Anime struct {
	ID            string         `gorm:"column:id;primaryKey"`
	AnidbID       *string        `gorm:"column:anidbid"`
	MalID         *int           `gorm:"column:mal_id"`
	URLSlug       *string        `gorm:"column:url_slug"`
	Type          *string        `gorm:"column:type"`
	TitleEn       *string        `gorm:"column:title_en"`
	TitleJp       *string        `gorm:"column:title_jp"`
	TitleRomaji   *string        `gorm:"column:title_romaji"`
	TitleKanji    *string        `gorm:"column:title_kanji"`
	TitleSynonyms types.JSONList `gorm:"column:title_synonyms"`
	ImageURL      *string        `gorm:"column:image_url"`
	Synopsis      *string        `gorm:"column:synopsis"`
	Episodes      *int           `gorm:"column:episodes"`
	Status        *string        `gorm:"column:status"`
	StartDate     *time.Time     `gorm:"column:start_date"`
	EndDate       *time.Time     `gorm:"column:end_date"`
	Genres        types.JSONList `gorm:"column:genres"`
	Duration      *string        `gorm:"column:duration"`
	Broadcast     *string        `gorm:"column:broadcast"`
	Source        *string        `gorm:"column:source"`
	Licensors     types.JSONList `gorm:"column:licensors"`
	Studios       types.JSONList `gorm:"column:studios"`
	Rating        *string        `gorm:"column:rating"`
	Ranking       *int           `gorm:"column:ranking"`
	SourceWorkID  *string        `gorm:"column:source_work_id"`
	CreatedAt     time.Time      `gorm:"column:created_at"`
	UpdatedAt     time.Time      `gorm:"column:updated_at"`
}

func (Anime) TableName() string { return "anime" }

// Repository is anime's data access.
type Repository interface {
	FindByID(ctx context.Context, id string) (*Anime, error)
	// FindByMalID is the oldest anime with that mal_id, or nil.
	FindByMalID(ctx context.Context, malID int) (*Anime, error)
	// Insert writes a new row with a fresh id, never matching an existing
	// one (no title matching); nil and empty fields take the defaults.
	// When another anime holds the mal_id the error wraps ErrMalIDTaken.
	Insert(ctx context.Context, in *Anime) (*Anime, error)
	// InsertAt inserts a row with in.ID (a deleted row's id, revived), never
	// updating one: when that id exists the error wraps ErrIDTaken, when
	// another anime holds the mal_id ErrMalIDTaken.
	InsertAt(ctx context.Context, in *Anime) (*Anime, error)
	// ClaimMalID gives the anime mal_id unless another anime holds it
	// (anime.mal_id is unique); heldBy is that anime's id.
	ClaimMalID(ctx context.Context, id string, malID int) (heldBy string, err error)
	// UpdateColumns sets exactly cols on the row (and moves updated_at).
	UpdateColumns(ctx context.Context, id string, cols map[string]any) error
	// Update writes the anime's non-empty fields to the row in.ID, except
	// skip columns, as Upsert updates one; never inserts: a row that no
	// longer exists is rowsql.ErrRowGone; writing a mal_id another row
	// holds is ErrMalIDTaken.
	Update(ctx context.Context, in *Anime, skip ...string) (*Anime, error)
	// Upsert writes the anime's non-empty fields (the Node scraper skipped
	// every falsy value: nil, "", 0). With in.ID set it updates that row;
	// otherwise it matches on title_en and title_jp (both when both are set,
	// else whichever is), and inserts when nothing matches.
	// skipOnUpdate columns are not written to an existing row.
	Upsert(ctx context.Context, in *Anime, skipOnUpdate ...string) (*Anime, error)
	// FindUnclaimedByTitle is the oldest anime with these titles (matched
	// as Upsert matches) that has no mal_id, no external_id row and no anime
	// link pointing at it, or nil.
	FindUnclaimedByTitle(ctx context.Context, titleEn, titleJp *string) (*Anime, error)
	SetSourceWork(ctx context.Context, animeID, workID string) error
	// Source is the anime's source column ("Manga", "Light novel"), or "".
	Source(ctx context.Context, animeID string) (string, error)
	// Duplicates is every anime sharing its title_en with another.
	Duplicates(ctx context.Context) ([]Anime, error)
	Delete(ctx context.Context, id string) error
	Count(ctx context.Context) (int64, error)
	// WithGenresAfter is up to limit anime with a non-empty genres list and
	// an id after afterID ("" starts at the beginning), ordered by id. Only
	// ID, TitleEn, TitleJp and Genres are filled in.
	WithGenresAfter(ctx context.Context, afterID string, limit int) ([]Anime, error)
	// LinkedCount is anime with a myanimelist_link pointing at them.
	LinkedCount(ctx context.Context) (int64, error)
	// Orphaned is anime no myanimelist_link points at.
	Orphaned(ctx context.Context) ([]Anime, error)
}
