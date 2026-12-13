package anime_season

import (
	"context"

	"github.com/google/uuid"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/rowsql"
	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
)

const table = "anime_seasons"

type AnimeSeasonRepository struct {
	db *db.DB
}

func NewAnimeSeasonRepository(database *db.DB) Repository {
	return &AnimeSeasonRepository{db: database}
}

// Upsert ports AnimeSeasonRepository.upsert: falsy fields dropped, matched on
// (anime_id, season) when both are set, updated in place or inserted. An empty
// status takes the column default, 'unknown'.
func (r *AnimeSeasonRepository) Upsert(ctx context.Context, in *AnimeSeason) (*AnimeSeason, error) {
	clean := types.Columns(in, types.Truthy, "created_at", "updated_at")
	var out AnimeSeason
	if in.AnimeID != "" && in.Season != "" {
		var existing AnimeSeason
		err := r.db.DB.WithContext(ctx).Where("anime_id = ? AND season = ?", in.AnimeID, in.Season).Take(&existing).Error
		missing, err := rowsql.NotFound(err)
		if err != nil {
			return nil, err
		}
		if !missing {
			delete(clean, "id")
			if _, err := rowsql.Update(ctx, r.db.DB, table, clean, true, &out, "id = ?", existing.ID); err != nil {
				return nil, err
			}
			return &out, nil
		}
	}
	if _, ok := clean["id"]; !ok {
		clean["id"] = uuid.NewString()
	}
	if err := rowsql.Insert(ctx, r.db.DB, table, clean, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
