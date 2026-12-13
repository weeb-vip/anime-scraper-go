package media_source_tag

import (
	"context"
	"fmt"

	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"gorm.io/gorm/clause"
)

type MediaSourceTagRepository struct {
	db *db.DB
}

func NewMediaSourceTagRepository(database *db.DB) Repository {
	return &MediaSourceTagRepository{db: database}
}

func (r *MediaSourceTagRepository) Replace(ctx context.Context, kind, mediaID, source string, rows []MediaSourceTag) error {
	keys := make([]string, len(rows))
	for i, row := range rows {
		if row.MediaKind != kind || row.MediaID != mediaID || row.Source != source {
			return fmt.Errorf("media_source_tag: row %d is not %s/%s/%s", i, kind, mediaID, source)
		}
		keys[i] = row.SourceKey
	}
	q := r.db.DB.WithContext(ctx)
	del := q.Where("media_kind = ? AND media_id = ? AND source = ?", kind, mediaID, source)
	if len(keys) > 0 {
		del = del.Where("source_key NOT IN ?", keys)
	}
	if err := del.Delete(&MediaSourceTag{}).Error; err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	return q.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "media_kind"}, {Name: "media_id"}, {Name: "source"}, {Name: "source_key"}},
		DoUpdates: clause.Assignments(map[string]any{
			"name":       clause.Column{Table: "excluded", Name: "name"},
			"rank":       clause.Column{Table: "excluded", Name: "rank"},
			"is_spoiler": clause.Column{Table: "excluded", Name: "is_spoiler"},
			"updated_at": clause.Expr{SQL: "CURRENT_TIMESTAMP"},
		}),
	}).Omit("updated_at").Create(&rows).Error
}

func (r *MediaSourceTagRepository) FindByMedia(ctx context.Context, kind, mediaID string) ([]MediaSourceTag, error) {
	var out []MediaSourceTag
	err := r.db.DB.WithContext(ctx).Where("media_kind = ? AND media_id = ?", kind, mediaID).
		Order("source, source_key").Find(&out).Error
	return out, err
}
