// Package source_record is the source_record table: the latest answer each
// source gave for each title, raw and mapped.
package source_record

import (
	"context"
	"time"
)

// SourceRecord is a row of source_record. Payload and Record are JSON text.
type SourceRecord struct {
	MediaKind string    `gorm:"column:media_kind;primaryKey"`
	Source    string    `gorm:"column:source;primaryKey"`
	SourceID  string    `gorm:"column:source_id;primaryKey"`
	Payload   string    `gorm:"column:payload"`
	Record    string    `gorm:"column:record"`
	Hash      string    `gorm:"column:hash"`
	FetchedAt time.Time `gorm:"column:fetched_at"`
}

func (SourceRecord) TableName() string { return "source_record" }

// Repository is source_record's data access.
type Repository interface {
	// Find is the stored record for one source id, or nil.
	Find(ctx context.Context, kind, source, sourceID string) (*SourceRecord, error)
	// Upsert writes payload, record and hash, and moves fetched_at to now.
	Upsert(ctx context.Context, in *SourceRecord) error
	// ForMedia is every stored record of the source ids external_id holds
	// for one of our titles.
	ForMedia(ctx context.Context, kind, mediaID string) ([]SourceRecord, error)
}
