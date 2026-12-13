package anime_character_anime_link

import (
	"context"

	"github.com/google/uuid"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/rowsql"
	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
)

const table = "anime_character_anime_link"

type AnimeCharacterAnimeLinkRepository struct {
	db *db.DB
}

func NewAnimeCharacterAnimeLinkRepository(database *db.DB) Repository {
	return &AnimeCharacterAnimeLinkRepository{db: database}
}

// Upsert is TypeORM's save({...found, ...data}) keyed on (anime_id, character_id): on a match
// only in's given fields that differ are written (and updated_at moves only
// then); otherwise a new row is inserted.
func (r *AnimeCharacterAnimeLinkRepository) Upsert(ctx context.Context, in *AnimeCharacterAnimeLink) (*AnimeCharacterAnimeLink, error) {
	var found AnimeCharacterAnimeLink
	err := r.db.DB.WithContext(ctx).Where("anime_id = ? AND character_id = ?", in.AnimeID, in.CharacterID).Take(&found).Error
	missing, err := rowsql.NotFound(err)
	if err != nil {
		return nil, err
	}
	var out AnimeCharacterAnimeLink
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

// RemoveLink drops the anime's link to one character.
func (r *AnimeCharacterAnimeLinkRepository) RemoveLink(ctx context.Context, animeID, characterID string) error {
	return r.db.DB.WithContext(ctx).Exec(`DELETE FROM "anime_character_anime_link" WHERE "anime_id" = ? AND "character_id" = ?`, animeID, characterID).Error
}
