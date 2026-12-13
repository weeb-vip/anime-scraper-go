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

func mediaTable(kind string) (string, error) {
	switch kind {
	case "anime":
		return `"anime"`, nil
	case "work":
		return `"work"`, nil
	}
	return "", fmt.Errorf("external_id: unknown media kind %q", kind)
}

func (r *ExternalIDRepository) MalIDs(ctx context.Context, kind, unmatchedBy string) ([]int, error) {
	table, err := mediaTable(kind)
	if err != nil {
		return nil, err
	}
	q := `SELECT DISTINCT t."mal_id" FROM ` + table + ` t WHERE t."mal_id" IS NOT NULL`
	var args []any
	if unmatchedBy != "" {
		q += ` AND NOT EXISTS (SELECT 1 FROM "external_id" e
			WHERE e."media_kind" = ? AND e."source" = ? AND e."media_id" = t."id")`
		args = append(args, kind, unmatchedBy)
	}
	var out []int
	err = r.db.DB.WithContext(ctx).Raw(q+` ORDER BY t."mal_id"`, args...).Scan(&out).Error
	return out, err
}

func (r *ExternalIDRepository) RepointOrphaned(ctx context.Context, in *ExternalID) (bool, error) {
	table, err := mediaTable(in.MediaKind)
	if err != nil {
		return false, err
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
