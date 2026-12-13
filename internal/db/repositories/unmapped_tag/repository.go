package unmapped_tag

import (
	"context"

	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/rowsql"
)

type UnmappedTagRepository struct {
	db *db.DB
}

func NewUnmappedTagRepository(database *db.DB) Repository {
	return &UnmappedTagRepository{db: database}
}

func (r *UnmappedTagRepository) Seen(ctx context.Context, s Sighting) error {
	return r.db.DB.WithContext(ctx).Exec(`INSERT INTO "unmapped_tag"
		("source", "source_key", "name", "example_media_kind", "example_media_id")
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT ("source", "source_key") DO UPDATE SET
		"name" = EXCLUDED."name",
		"seen_count" = "unmapped_tag"."seen_count" + 1,
		"last_seen" = CURRENT_TIMESTAMP,
		"example_media_kind" = EXCLUDED."example_media_kind",
		"example_media_id" = EXCLUDED."example_media_id"`,
		s.Source, s.SourceKey, s.Name, s.MediaKind, s.MediaID).Error
}

func (r *UnmappedTagRepository) Delete(ctx context.Context, source, key string) error {
	return r.db.DB.WithContext(ctx).Exec(`DELETE FROM "unmapped_tag" WHERE "source" = ? AND "source_key" = ?`, source, key).Error
}

func (r *UnmappedTagRepository) Find(ctx context.Context, source, key string) (*UnmappedTag, error) {
	var u UnmappedTag
	err := r.db.DB.WithContext(ctx).Where("source = ? AND source_key = ?", source, key).Take(&u).Error
	if missing, err := rowsql.NotFound(err); missing || err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *UnmappedTagRepository) List(ctx context.Context, limit int) ([]UnmappedTag, error) {
	var out []UnmappedTag
	q := r.db.DB.WithContext(ctx).Order("seen_count DESC, source, source_key")
	if limit > 0 {
		q = q.Limit(limit)
	}
	err := q.Find(&out).Error
	return out, err
}
