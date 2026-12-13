package external_id

import (
	"context"
	"fmt"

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

func (r *ExternalIDRepository) RepointOrphaned(ctx context.Context, in *ExternalID) (bool, error) {
	var table string
	switch in.MediaKind {
	case "anime":
		table = `"anime"`
	case "work":
		table = `"work"`
	default:
		return false, fmt.Errorf("external_id: unknown media kind %q", in.MediaKind)
	}
	matchedBy := in.MatchedBy
	if matchedBy == "" {
		matchedBy = MatchedSource
	}
	res := r.db.DB.WithContext(ctx).Exec(`
		UPDATE "external_id" e SET "media_id" = ?, "url" = COALESCE(?, e."url"), "matched_by" = ?
		WHERE e."media_kind" = ? AND e."source" = ? AND e."source_id" = ?
		  AND NOT EXISTS (SELECT 1 FROM `+table+` t WHERE t."id" = e."media_id")`,
		in.MediaID, in.URL, matchedBy, in.MediaKind, in.Source, in.SourceID)
	return res.RowsAffected == 1, res.Error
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

func (r *ExternalIDRepository) SourceIDs(ctx context.Context, kind, source string, limit int) ([]string, error) {
	q := `
		SELECT e.source_id
		FROM "external_id" e
		WHERE e.media_kind = ? AND e.source = ?
		ORDER BY e.checked_at ASC NULLS FIRST, e.source_id`
	args := []any{kind, source}
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
	}
	var out []string
	err := r.db.DB.WithContext(ctx).Raw(q, args...).Scan(&out).Error
	return out, err
}

func (r *ExternalIDRepository) Touch(ctx context.Context, kind, source, sourceID string) error {
	return r.db.DB.WithContext(ctx).Exec(`
		UPDATE "external_id" SET "checked_at" = CURRENT_TIMESTAMP
		WHERE "media_kind" = ? AND "source" = ? AND "source_id" = ?`, kind, source, sourceID).Error
}

func (r *ExternalIDRepository) Delete(ctx context.Context, kind, source, sourceID string) (bool, error) {
	res := r.db.DB.WithContext(ctx).Exec(`
		DELETE FROM "external_id"
		WHERE "media_kind" = ? AND "source" = ? AND "source_id" = ?`, kind, source, sourceID)
	return res.RowsAffected > 0, res.Error
}
