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

func (r *ExternalIDRepository) SourceIDs(ctx context.Context, kind, source string, limit int) ([]string, error) {
	q := `
		SELECT e.source_id
		FROM "external_id" e
		JOIN "` + titleTable(kind) + `" t ON t."id" = e.media_id
		WHERE e.media_kind = ? AND e.source = ? AND e.retired_at IS NULL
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

// titleTable is the table of our titles of kind.
func titleTable(kind string) string {
	if kind == "anime" {
		return "anime"
	}
	return "work"
}

func (r *ExternalIDRepository) Touch(ctx context.Context, kind, source, sourceID string, fetched bool) error {
	set := `"checked_at" = CURRENT_TIMESTAMP`
	if fetched {
		set += `, "gone_count" = 0, "gone_at" = NULL`
	}
	return r.db.DB.WithContext(ctx).Exec(`
		UPDATE "external_id" SET `+set+`
		WHERE "media_kind" = ? AND "source" = ? AND "source_id" = ?`, kind, source, sourceID).Error
}

func (r *ExternalIDRepository) MarkGone(ctx context.Context, kind, source, sourceID string) (int, error) {
	var n []int
	err := r.db.DB.WithContext(ctx).Raw(`
		UPDATE "external_id"
		SET "gone_count" = "gone_count" + 1, "gone_at" = CURRENT_TIMESTAMP, "checked_at" = CURRENT_TIMESTAMP
		WHERE "media_kind" = ? AND "source" = ? AND "source_id" = ?
		RETURNING "gone_count"`, kind, source, sourceID).Scan(&n).Error
	if err != nil || len(n) == 0 {
		return 0, err
	}
	return n[0], nil
}

func (r *ExternalIDRepository) Retire(ctx context.Context, kind, source, sourceID string) error {
	return r.db.DB.WithContext(ctx).Exec(`
		UPDATE "external_id" SET "retired_at" = CURRENT_TIMESTAMP, "checked_at" = CURRENT_TIMESTAMP
		WHERE "media_kind" = ? AND "source" = ? AND "source_id" = ? AND "retired_at" IS NULL`, kind, source, sourceID).Error
}

func (r *ExternalIDRepository) Rekey(ctx context.Context, kind, source, from, to string) (bool, error) {
	res := r.db.DB.WithContext(ctx).Exec(`
		UPDATE "external_id" e SET "source_id" = ?, "gone_count" = 0, "gone_at" = NULL
		WHERE e."media_kind" = ? AND e."source" = ? AND e."source_id" = ?
		  AND NOT EXISTS (SELECT 1 FROM "external_id" o
		                  WHERE o."media_kind" = e."media_kind" AND o."source" = e."source" AND o."source_id" = ?)`,
		to, kind, source, from, to)
	return res.RowsAffected > 0, res.Error
}

func (r *ExternalIDRepository) Delete(ctx context.Context, kind, source, sourceID string) (bool, error) {
	res := r.db.DB.WithContext(ctx).Exec(`
		DELETE FROM "external_id"
		WHERE "media_kind" = ? AND "source" = ? AND "source_id" = ?`, kind, source, sourceID)
	return res.RowsAffected > 0, res.Error
}
