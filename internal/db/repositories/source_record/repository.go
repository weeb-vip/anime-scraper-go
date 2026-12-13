package source_record

import (
	"context"

	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/rowsql"
)

type SourceRecordRepository struct {
	db *db.DB
}

func NewSourceRecordRepository(database *db.DB) Repository {
	return &SourceRecordRepository{db: database}
}

// The jsonb columns are read as text and written with an explicit cast, so
// the driver never has to guess how to encode them.
const selectCols = `sr."media_kind", sr."source", sr."source_id", sr."payload"::text AS payload,
	sr."record"::text AS record, sr."hash", sr."fetched_at"`

func (r *SourceRecordRepository) Find(ctx context.Context, kind, source, sourceID string) (*SourceRecord, error) {
	var out []SourceRecord
	err := r.db.DB.WithContext(ctx).Raw(`SELECT `+selectCols+` FROM "source_record" sr
		WHERE sr."media_kind" = ? AND sr."source" = ? AND sr."source_id" = ?`, kind, source, sourceID).
		Scan(&out).Error
	if missing, err := rowsql.NotFound(err); missing || err != nil || len(out) == 0 {
		return nil, err
	}
	return &out[0], nil
}

func (r *SourceRecordRepository) Upsert(ctx context.Context, in *SourceRecord) error {
	return r.db.DB.WithContext(ctx).Exec(`
		INSERT INTO "source_record" ("media_kind", "source", "source_id", "payload", "record", "hash", "fetched_at")
		VALUES (?, ?, ?, ?::jsonb, ?::jsonb, ?, CURRENT_TIMESTAMP)
		ON CONFLICT ("media_kind", "source", "source_id") DO UPDATE
		SET "payload" = EXCLUDED."payload", "record" = EXCLUDED."record",
		    "hash" = EXCLUDED."hash", "fetched_at" = CURRENT_TIMESTAMP`,
		in.MediaKind, in.Source, in.SourceID, in.Payload, in.Record, in.Hash).Error
}

func (r *SourceRecordRepository) ForMedia(ctx context.Context, kind, mediaID string) ([]SourceRecord, error) {
	var out []SourceRecord
	err := r.db.DB.WithContext(ctx).Raw(`SELECT `+selectCols+` FROM "source_record" sr
		JOIN "external_id" e ON e."media_kind" = sr."media_kind" AND e."source" = sr."source" AND e."source_id" = sr."source_id"
		WHERE e."media_kind" = ? AND e."media_id" = ? AND e."retired_at" IS NULL
		ORDER BY sr."source", sr."source_id"`, kind, mediaID).Scan(&out).Error
	return out, err
}
