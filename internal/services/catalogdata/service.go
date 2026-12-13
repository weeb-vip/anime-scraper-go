// Package catalogdata is the business logic over the multi-source catalog's
// own tables: external_id, source_record and field_provenance.
package catalogdata

import (
	"context"

	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/field_provenance"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/source_record"
)

// CatalogDataServiceImpl is what the catalog matcher, store and merger use.
// kind is "anime" or "work" throughout.
type CatalogDataServiceImpl interface {
	FindExternalID(ctx context.Context, kind, source, sourceID string) (*external_id.ExternalID, error)
	ExternalIDs(ctx context.Context, kind, mediaID string) ([]external_id.ExternalID, error)
	// LinkExternalID inserts the row unless that source id is already
	// matched; it never repoints one. It reports whether it inserted.
	LinkExternalID(ctx context.Context, e *external_id.ExternalID) (bool, error)
	// SourceIDs is every id of source matched to one of our titles, least
	// recently tried first (limit 0: all). Sources without a listing of
	// their own (MangaUpdates) sync these.
	SourceIDs(ctx context.Context, kind, source string, limit int) ([]string, error)
	// TouchExternalID records that a sync tried the id (checked_at);
	// fetched also resets its gone count.
	TouchExternalID(ctx context.Context, kind, source, sourceID string, fetched bool) error
	// MarkExternalIDGone counts a "no such id" answer; it returns the count
	// in a row.
	MarkExternalIDGone(ctx context.Context, kind, source, sourceID string) (int, error)
	// SoftRetireExternalID marks the row retired; it stays, so the id is
	// not linked again.
	SoftRetireExternalID(ctx context.Context, kind, source, sourceID string) error
	// RekeyExternalID moves the row to another source id unless that id
	// has a row; it reports whether it moved it.
	RekeyExternalID(ctx context.Context, kind, source, from, to string) (bool, error)
	// RetireExternalID removes the row (a corrected crosswalk replaces it);
	// it reports whether there was one.
	RetireExternalID(ctx context.Context, kind, source, sourceID string) (bool, error)
	// RepointOrphanedExternalID moves the row to e.MediaID only when the
	// title it names no longer exists; it reports whether it moved it.
	RepointOrphanedExternalID(ctx context.Context, e *external_id.ExternalID) (bool, error)
	// MalIDs is the distinct MAL id of our titles of kind; when unmatchedBy
	// is set, only of titles that source has not been matched to.
	MalIDs(ctx context.Context, kind, unmatchedBy string) ([]int, error)

	SourceRecord(ctx context.Context, kind, source, sourceID string) (*source_record.SourceRecord, error)
	SaveSourceRecord(ctx context.Context, r *source_record.SourceRecord) error
	// SourceRecordsForMedia is the stored record of every source id matched
	// to the title.
	SourceRecordsForMedia(ctx context.Context, kind, mediaID string) ([]source_record.SourceRecord, error)

	Provenance(ctx context.Context, kind, mediaID string) ([]field_provenance.FieldProvenance, error)
	// SetProvenance records source for field unless the field is locked.
	SetProvenance(ctx context.Context, kind, mediaID, field, source string) error
	// SetProvenances is SetProvenance for several fields of one title
	// (field to source), in one statement.
	SetProvenances(ctx context.Context, kind, mediaID string, sources map[string]string) error
	// LockField locks (or unlocks) a field against merges.
	LockField(ctx context.Context, kind, mediaID, field, source string, locked bool) error
}

type CatalogDataService struct {
	IDRepo     external_id.Repository
	RecordRepo source_record.Repository
	ProvRepo   field_provenance.Repository
}

func NewCatalogDataService(ids external_id.Repository, records source_record.Repository, provenance field_provenance.Repository) CatalogDataServiceImpl {
	return &CatalogDataService{IDRepo: ids, RecordRepo: records, ProvRepo: provenance}
}

func (s *CatalogDataService) FindExternalID(ctx context.Context, kind, source, sourceID string) (*external_id.ExternalID, error) {
	return s.IDRepo.Find(ctx, kind, source, sourceID)
}

func (s *CatalogDataService) ExternalIDs(ctx context.Context, kind, mediaID string) ([]external_id.ExternalID, error) {
	return s.IDRepo.ForMedia(ctx, kind, mediaID)
}

func (s *CatalogDataService) LinkExternalID(ctx context.Context, e *external_id.ExternalID) (bool, error) {
	return s.IDRepo.Insert(ctx, e)
}

func (s *CatalogDataService) TouchExternalID(ctx context.Context, kind, source, sourceID string, fetched bool) error {
	return s.IDRepo.Touch(ctx, kind, source, sourceID, fetched)
}

func (s *CatalogDataService) MarkExternalIDGone(ctx context.Context, kind, source, sourceID string) (int, error) {
	return s.IDRepo.MarkGone(ctx, kind, source, sourceID)
}

func (s *CatalogDataService) SoftRetireExternalID(ctx context.Context, kind, source, sourceID string) error {
	e, err := s.IDRepo.Find(ctx, kind, source, sourceID)
	if err != nil || e == nil {
		return err
	}
	if err := s.IDRepo.Retire(ctx, kind, source, sourceID); err != nil {
		return err
	}
	return s.clearProvenance(ctx, e)
}

// clearProvenance drops e's source from its title's field_provenance once
// e no longer links it, unless another live id of that source still does.
// The merger already ignores a source with no live record; this keeps the
// table honest too.
func (s *CatalogDataService) clearProvenance(ctx context.Context, e *external_id.ExternalID) error {
	rows, err := s.IDRepo.ForMedia(ctx, e.MediaKind, e.MediaID)
	if err != nil {
		return err
	}
	for _, o := range rows {
		if o.Source == e.Source && o.SourceID != e.SourceID && !o.Retired() {
			return nil
		}
	}
	return s.ProvRepo.ClearSource(ctx, e.MediaKind, e.MediaID, e.Source)
}

func (s *CatalogDataService) RekeyExternalID(ctx context.Context, kind, source, from, to string) (bool, error) {
	return s.IDRepo.Rekey(ctx, kind, source, from, to)
}

func (s *CatalogDataService) RetireExternalID(ctx context.Context, kind, source, sourceID string) (bool, error) {
	e, err := s.IDRepo.Find(ctx, kind, source, sourceID)
	if err != nil || e == nil {
		return false, err
	}
	ok, err := s.IDRepo.Delete(ctx, kind, source, sourceID)
	if err != nil || !ok {
		return ok, err
	}
	return true, s.clearProvenance(ctx, e)
}

func (s *CatalogDataService) SourceIDs(ctx context.Context, kind, source string, limit int) ([]string, error) {
	return s.IDRepo.SourceIDs(ctx, kind, source, limit)
}

func (s *CatalogDataService) RepointOrphanedExternalID(ctx context.Context, e *external_id.ExternalID) (bool, error) {
	return s.IDRepo.RepointOrphaned(ctx, e)
}

func (s *CatalogDataService) MalIDs(ctx context.Context, kind, unmatchedBy string) ([]int, error) {
	return s.IDRepo.MalIDs(ctx, kind, unmatchedBy)
}

func (s *CatalogDataService) SourceRecord(ctx context.Context, kind, source, sourceID string) (*source_record.SourceRecord, error) {
	return s.RecordRepo.Find(ctx, kind, source, sourceID)
}

func (s *CatalogDataService) SaveSourceRecord(ctx context.Context, r *source_record.SourceRecord) error {
	return s.RecordRepo.Upsert(ctx, r)
}

func (s *CatalogDataService) SourceRecordsForMedia(ctx context.Context, kind, mediaID string) ([]source_record.SourceRecord, error) {
	return s.RecordRepo.ForMedia(ctx, kind, mediaID)
}

func (s *CatalogDataService) Provenance(ctx context.Context, kind, mediaID string) ([]field_provenance.FieldProvenance, error) {
	return s.ProvRepo.ForMedia(ctx, kind, mediaID)
}

func (s *CatalogDataService) SetProvenance(ctx context.Context, kind, mediaID, field, source string) error {
	_, err := s.ProvRepo.Set(ctx, kind, mediaID, field, source)
	return err
}

func (s *CatalogDataService) SetProvenances(ctx context.Context, kind, mediaID string, sources map[string]string) error {
	_, err := s.ProvRepo.SetMany(ctx, kind, mediaID, sources)
	return err
}

func (s *CatalogDataService) LockField(ctx context.Context, kind, mediaID, field, source string, locked bool) error {
	return s.ProvRepo.SetLocked(ctx, kind, mediaID, field, source, locked)
}
