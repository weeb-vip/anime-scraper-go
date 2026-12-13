package anime_staff

import (
	"context"

	"github.com/google/uuid"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/rowsql"
	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
)

const table = "anime_staff"

type AnimeStaffRepository struct {
	db *db.DB
}

func NewAnimeStaffRepository(database *db.DB) Repository {
	return &AnimeStaffRepository{db: database}
}

// Upsert is TypeORM's save({...found, ...data}) keyed on (given_name, family_name): on a match
// only in's given fields that differ are written (and updated_at moves only
// then); otherwise a new row is inserted.
func (r *AnimeStaffRepository) Upsert(ctx context.Context, in *AnimeStaff) (*AnimeStaff, error) {
	var found AnimeStaff
	err := r.db.DB.WithContext(ctx).Where("given_name = ? AND family_name = ?", in.GivenName, in.FamilyName).Take(&found).Error
	missing, err := rowsql.NotFound(err)
	if err != nil {
		return nil, err
	}
	var out AnimeStaff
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
