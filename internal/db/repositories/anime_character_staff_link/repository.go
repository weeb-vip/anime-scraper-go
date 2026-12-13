package anime_character_staff_link

import (
	"context"

	"github.com/google/uuid"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/rowsql"
	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
)

const table = "anime_character_staff_link"

type AnimeCharacterStaffLinkRepository struct {
	db *db.DB
}

func NewAnimeCharacterStaffLinkRepository(database *db.DB) Repository {
	return &AnimeCharacterStaffLinkRepository{db: database}
}

// Upsert is TypeORM's save({...found, ...data}) keyed on (character_id, staff_id): on a match
// only in's given fields that differ are written (and updated_at moves only
// then); otherwise a new row is inserted.
func (r *AnimeCharacterStaffLinkRepository) Upsert(ctx context.Context, in *AnimeCharacterStaffLink) (*AnimeCharacterStaffLink, error) {
	var found AnimeCharacterStaffLink
	err := r.db.DB.WithContext(ctx).Where("character_id = ? AND staff_id = ?", in.CharacterID, in.StaffID).Take(&found).Error
	missing, err := rowsql.NotFound(err)
	if err != nil {
		return nil, err
	}
	var out AnimeCharacterStaffLink
	if !missing {
		data := types.Columns(in, types.Defined, "id", "created_at", "updated_at")
		if err := rowsql.SaveMerge(ctx, r.db.DB, table, "id", found.ID, &found, data, &out); err != nil {
			return nil, err
		}
		return &out, nil
	}
	cols := types.Columns(in, types.InsertValue, "created_at", "updated_at")
	if in.ID == "" {
		cols["id"] = uuid.NewString()
	}
	if err := rowsql.Insert(ctx, r.db.DB, table, cols, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
