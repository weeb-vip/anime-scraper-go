package work_character_link

import (
	"context"

	"github.com/google/uuid"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/rowsql"
	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
)

const table = "work_character_link"

type WorkCharacterLinkRepository struct {
	db *db.DB
}

func NewWorkCharacterLinkRepository(database *db.DB) Repository {
	return &WorkCharacterLinkRepository{db: database}
}

// Upsert is save({...found, ...data}) keyed on (work_id, character_id).
func (r *WorkCharacterLinkRepository) Upsert(ctx context.Context, in *WorkCharacterLink) (*WorkCharacterLink, error) {
	var found WorkCharacterLink
	err := r.db.DB.WithContext(ctx).Where("work_id = ? AND character_id = ?", in.WorkID, in.CharacterID).Take(&found).Error
	missing, err := rowsql.NotFound(err)
	if err != nil {
		return nil, err
	}
	var out WorkCharacterLink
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
