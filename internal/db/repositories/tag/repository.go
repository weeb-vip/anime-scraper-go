package tag

import (
	"context"

	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/rowsql"
)

type TagRepository struct {
	db *db.DB
}

func NewTagRepository(database *db.DB) Repository {
	return &TagRepository{db: database}
}

func (r *TagRepository) FindAll(ctx context.Context) ([]Tag, error) {
	var out []Tag
	err := r.db.DB.WithContext(ctx).Order("id").Find(&out).Error
	return out, err
}

func (r *TagRepository) FindBySlug(ctx context.Context, slug string) (*Tag, error) {
	var t Tag
	err := r.db.DB.WithContext(ctx).Where("slug = ?", slug).Take(&t).Error
	if missing, err := rowsql.NotFound(err); missing || err != nil {
		return nil, err
	}
	return &t, nil
}

func (r *TagRepository) InsertIfMissing(ctx context.Context, t *Tag) (int64, bool, error) {
	var ids []int64
	err := r.db.DB.WithContext(ctx).Raw(`INSERT INTO "tag" ("slug", "name", "category", "description", "is_adult", "parent_id")
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT ("slug") DO NOTHING RETURNING "id"`,
		t.Slug, t.Name, t.Category, t.Description, t.IsAdult, t.ParentID).Scan(&ids).Error
	if err != nil {
		return 0, false, err
	}
	if len(ids) == 1 {
		return ids[0], true, nil
	}
	var id int64
	if err := r.db.DB.WithContext(ctx).Raw(`SELECT "id" FROM "tag" WHERE "slug" = ?`, t.Slug).Row().Scan(&id); err != nil {
		return 0, false, err
	}
	return id, false, nil
}

func (r *TagRepository) SetParent(ctx context.Context, id, parentID int64) error {
	return r.db.DB.WithContext(ctx).Exec(`UPDATE "tag" SET "parent_id" = ?, "updated_at" = CURRENT_TIMESTAMP WHERE "id" = ?`,
		parentID, id).Error
}
