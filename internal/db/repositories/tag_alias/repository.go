package tag_alias

import (
	"context"

	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/rowsql"
)

type TagAliasRepository struct {
	db *db.DB
}

func NewTagAliasRepository(database *db.DB) Repository {
	return &TagAliasRepository{db: database}
}

func (r *TagAliasRepository) Find(ctx context.Context, source, key string) (*TagAlias, error) {
	var a TagAlias
	err := r.db.DB.WithContext(ctx).Where("source = ? AND source_key = ?", source, key).Take(&a).Error
	if missing, err := rowsql.NotFound(err); missing || err != nil {
		return nil, err
	}
	return &a, nil
}

func (r *TagAliasRepository) MissingKeys(ctx context.Context, source string, keys []string) ([]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	var have []string
	err := r.db.DB.WithContext(ctx).Model(&TagAlias{}).
		Where("source = ? AND source_key IN ?", source, keys).Pluck("source_key", &have).Error
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(have))
	for _, k := range have {
		known[k] = true
	}
	var missing []string
	for _, k := range keys {
		if !known[k] {
			missing = append(missing, k)
		}
	}
	return missing, nil
}

func (r *TagAliasRepository) InsertIfMissing(ctx context.Context, a *TagAlias) (bool, error) {
	res := r.db.DB.WithContext(ctx).Exec(`INSERT INTO "tag_alias" ("source", "source_key", "tag_id", "ignored", "created_by")
		VALUES (?, ?, ?, ?, ?) ON CONFLICT ("source", "source_key") DO NOTHING`,
		a.Source, a.SourceKey, a.TagID, a.Ignored, a.CreatedBy)
	return res.RowsAffected == 1, res.Error
}

func (r *TagAliasRepository) Upsert(ctx context.Context, a *TagAlias) error {
	return r.db.DB.WithContext(ctx).Exec(`INSERT INTO "tag_alias" ("source", "source_key", "tag_id", "ignored", "created_by")
		VALUES (?, ?, ?, ?, ?) ON CONFLICT ("source", "source_key") DO UPDATE SET
		"tag_id" = EXCLUDED."tag_id", "ignored" = EXCLUDED."ignored",
		"created_by" = EXCLUDED."created_by", "updated_at" = CURRENT_TIMESTAMP`,
		a.Source, a.SourceKey, a.TagID, a.Ignored, a.CreatedBy).Error
}
