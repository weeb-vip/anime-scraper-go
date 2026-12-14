package field_provenance

import (
	"context"
	"sort"
	"strings"

	"github.com/weeb-vip/anime-scraper-go/internal/db"
)

type FieldProvenanceRepository struct {
	db *db.DB
}

func NewFieldProvenanceRepository(database *db.DB) Repository {
	return &FieldProvenanceRepository{db: database}
}

func (r *FieldProvenanceRepository) ForMedia(ctx context.Context, kind, mediaID string) ([]FieldProvenance, error) {
	var out []FieldProvenance
	err := r.db.DB.WithContext(ctx).
		Where("media_kind = ? AND media_id = ?", kind, mediaID).
		Order("field").
		Find(&out).Error
	return out, err
}

func (r *FieldProvenanceRepository) Set(ctx context.Context, kind, mediaID, field, source string) (bool, error) {
	res := r.db.DB.WithContext(ctx).Exec(`
		INSERT INTO "field_provenance" ("media_kind", "media_id", "field", "source")
		VALUES (?, ?, ?, ?)
		ON CONFLICT ("media_kind", "media_id", "field") DO UPDATE
		SET "source" = EXCLUDED."source", "updated_at" = CURRENT_TIMESTAMP
		WHERE NOT "field_provenance"."locked"`,
		kind, mediaID, field, source)
	return res.RowsAffected == 1, res.Error
}

func (r *FieldProvenanceRepository) SetMany(ctx context.Context, kind, mediaID string, sources map[string]string) (int, error) {
	if len(sources) == 0 {
		return 0, nil
	}
	// Field order, so two merges of one title lock its rows in one order.
	fields := make([]string, 0, len(sources))
	for f := range sources {
		fields = append(fields, f)
	}
	sort.Strings(fields)
	rows := make([]string, len(fields))
	args := make([]any, 0, 4*len(fields))
	for i, f := range fields {
		rows[i] = "(?, ?, ?, ?)"
		args = append(args, kind, mediaID, f, sources[f])
	}
	res := r.db.DB.WithContext(ctx).Exec(`
		INSERT INTO "field_provenance" ("media_kind", "media_id", "field", "source")
		VALUES `+strings.Join(rows, ", ")+`
		ON CONFLICT ("media_kind", "media_id", "field") DO UPDATE
		SET "source" = EXCLUDED."source", "updated_at" = CURRENT_TIMESTAMP
		WHERE NOT "field_provenance"."locked"`,
		args...)
	return int(res.RowsAffected), res.Error
}

func (r *FieldProvenanceRepository) SetLocked(ctx context.Context, kind, mediaID, field, source string, locked bool) error {
	return r.db.DB.WithContext(ctx).Exec(`
		INSERT INTO "field_provenance" ("media_kind", "media_id", "field", "source", "locked", "locked_by")
		VALUES (?, ?, ?, ?, ?, CASE WHEN ? THEN ? END)
		ON CONFLICT ("media_kind", "media_id", "field") DO UPDATE
		SET "locked" = EXCLUDED."locked",
		    "locked_by" = CASE WHEN "field_provenance"."locked" AND EXCLUDED."locked"
		                       THEN "field_provenance"."locked_by" ELSE EXCLUDED."locked_by" END,
		    "updated_at" = CURRENT_TIMESTAMP`,
		kind, mediaID, field, source, locked, locked, LockedByScraper).Error
}

func (r *FieldProvenanceRepository) ClearSource(ctx context.Context, kind, mediaID, source string) error {
	return r.db.DB.WithContext(ctx).Exec(`
		DELETE FROM "field_provenance"
		WHERE "media_kind" = ? AND "media_id" = ? AND "source" = ? AND NOT "locked"`,
		kind, mediaID, source).Error
}
