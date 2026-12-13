package anime_episode

import (
	"context"

	"github.com/google/uuid"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/rowsql"
	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
)

const table = "anime_episodes"

type AnimeEpisodeRepository struct {
	db *db.DB
}

func NewAnimeEpisodeRepository(database *db.DB) Repository {
	return &AnimeEpisodeRepository{db: database}
}

// Upsert is TypeORM's save({...found, ...data}) keyed on (anime_id, episode): on a match
// only in's given fields that differ are written (and updated_at moves only
// then); otherwise a new row is inserted.
func (r *AnimeEpisodeRepository) Upsert(ctx context.Context, in *AnimeEpisode) (*AnimeEpisode, error) {
	var found AnimeEpisode
	err := r.db.DB.WithContext(ctx).Where("anime_id = ? AND episode = ?", in.AnimeID, in.Episode).Take(&found).Error
	missing, err := rowsql.NotFound(err)
	if err != nil {
		return nil, err
	}
	var out AnimeEpisode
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

func (r *AnimeEpisodeRepository) DeleteByAnimeID(ctx context.Context, animeID string) error {
	return r.db.DB.WithContext(ctx).Exec(`DELETE FROM "anime_episodes" WHERE "anime_id" = ?`, animeID).Error
}
