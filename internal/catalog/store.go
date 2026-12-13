package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/source_record"
)

// Fetched is a record with the raw answer it was mapped from.
type Fetched struct {
	Record *Record
	// Payload is the source's raw JSON for the title (stored in
	// source_record.payload and hashed). Empty means the record itself.
	Payload json.RawMessage
	// Err is set when the source read the title but could not map it:
	// Record then carries only its Ref. The sync counts it failed (Warn)
	// and carries on with the next title.
	Err error
}

func (f Fetched) payload() (json.RawMessage, error) {
	if len(f.Payload) > 0 {
		return f.Payload, nil
	}
	return json.Marshal(f.Record)
}

// Hash is the hex sha256 of a payload.
func Hash(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// Store keeps source_record: the raw payload, the mapped record and the
// payload's hash, so a title whose answer has not changed is skipped.
type Store struct {
	Data Data
}

// Unchanged says the stored payload hash equals f's; it also returns f's
// hash.
func (s *Store) Unchanged(ctx context.Context, f Fetched) (bool, string, error) {
	p, err := f.payload()
	if err != nil {
		return false, "", err
	}
	h := Hash(p)
	ref := f.Record.Ref
	existing, err := s.Data.SourceRecord(ctx, string(ref.Kind), ref.Source, ref.SourceID)
	if err != nil {
		return false, h, err
	}
	return existing != nil && existing.Hash == h, h, nil
}

// Save writes f to source_record (fetched_at moves to now).
func (s *Store) Save(ctx context.Context, f Fetched) error {
	p, err := f.payload()
	if err != nil {
		return err
	}
	rec, err := json.Marshal(f.Record)
	if err != nil {
		return err
	}
	ref := f.Record.Ref
	return s.Data.SaveSourceRecord(ctx, &source_record.SourceRecord{
		MediaKind: string(ref.Kind), Source: ref.Source, SourceID: ref.SourceID,
		Payload: string(p), Record: string(rec), Hash: Hash(p),
	})
}
