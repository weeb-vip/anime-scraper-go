package external_id

import (
	"context"

	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/rowsql"
)

type ExternalIDRepository struct {
	db *db.DB
}

func NewExternalIDRepository(database *db.DB) Repository {
	return &ExternalIDRepository{db: database}
}

func (r *ExternalIDRepository) Find(ctx context.Context, kind, source, sourceID string) (*ExternalID, error) {
	var e ExternalID
	err := r.db.DB.WithContext(ctx).
		Where("media_kind = ? AND source = ? AND source_id = ?", kind, source, sourceID).
		Take(&e).Error
	if missing, err := rowsql.NotFound(err); missing || err != nil {
		return nil, err
	}
	return &e, nil
}

func (r *ExternalIDRepository) ForMedia(ctx context.Context, kind, mediaID string) ([]ExternalID, error) {
	var out []ExternalID
	err := r.db.DB.WithContext(ctx).
		Where("media_kind = ? AND media_id = ?", kind, mediaID).
		Order("source, source_id").
		Find(&out).Error
	return out, err
}

func (r *ExternalIDRepository) Insert(ctx context.Context, in *ExternalID) (bool, error) {
	matchedBy := in.MatchedBy
	if matchedBy == "" {
		matchedBy = MatchedSource
	}
	res := r.db.DB.WithContext(ctx).Exec(`
		INSERT INTO "external_id" ("media_kind", "source", "source_id", "media_id", "url", "matched_by")
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT ("media_kind", "source", "source_id") DO NOTHING`,
		in.MediaKind, in.Source, in.SourceID, in.MediaID, in.URL, matchedBy)
	return res.RowsAffected == 1, res.Error
}
