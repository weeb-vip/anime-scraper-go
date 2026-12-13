package catalog

import (
	"context"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/field_provenance"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/source_record"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

func key(parts ...string) string { return fmt.Sprint(parts) }

// fakeData is the catalog tables in memory.
type fakeData struct {
	ids     map[string]external_id.ExternalID
	records map[string]source_record.SourceRecord
	prov    map[string]field_provenance.FieldProvenance
	writes  int
	// deleted is titles that no longer exist (for repointing).
	deleted map[string]bool
	clock   int64
	touched []string
}

func newFakeData() *fakeData {
	return &fakeData{
		deleted: map[string]bool{},
		ids:     map[string]external_id.ExternalID{},
		records: map[string]source_record.SourceRecord{},
		prov:    map[string]field_provenance.FieldProvenance{},
	}
}

func (d *fakeData) FindExternalID(_ context.Context, kind, source, id string) (*external_id.ExternalID, error) {
	if e, ok := d.ids[key(kind, source, id)]; ok {
		return &e, nil
	}
	return nil, nil
}

func (d *fakeData) ExternalIDs(_ context.Context, kind, mediaID string) ([]external_id.ExternalID, error) {
	var out []external_id.ExternalID
	for _, e := range d.ids {
		if e.MediaKind == kind && e.MediaID == mediaID {
			out = append(out, e)
		}
	}
	return out, nil
}

func (d *fakeData) LinkExternalID(_ context.Context, e *external_id.ExternalID) (bool, error) {
	k := key(e.MediaKind, e.Source, e.SourceID)
	if _, ok := d.ids[k]; ok {
		return false, nil
	}
	d.writes++
	d.ids[k] = *e
	return true, nil
}

// SourceIDs orders like the repository: never tried first, then least
// recently tried, then by id.
func (d *fakeData) SourceIDs(_ context.Context, kind, source string, limit int) ([]string, error) {
	var rows []external_id.ExternalID
	for _, e := range d.ids {
		if e.MediaKind == kind && e.Source == source && e.RetiredAt == nil && !d.deleted[e.MediaID] {
			rows = append(rows, e)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i].CheckedAt, rows[j].CheckedAt
		switch {
		case a == nil && b != nil:
			return true
		case a != nil && b == nil:
			return false
		case a != nil && !a.Equal(*b):
			return a.Before(*b)
		}
		return rows[i].SourceID < rows[j].SourceID
	})
	var out []string
	for _, e := range rows {
		out = append(out, e.SourceID)
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// TouchExternalID stamps checked_at from a clock that only moves forward.
func (d *fakeData) TouchExternalID(_ context.Context, kind, source, sourceID string, fetched bool) error {
	k := key(kind, source, sourceID)
	e, ok := d.ids[k]
	if !ok {
		return nil
	}
	d.clock++
	at := time.Unix(d.clock, 0)
	e.CheckedAt = &at
	if fetched {
		e.GoneCount, e.GoneAt = 0, nil
	}
	d.ids[k] = e
	d.touched = append(d.touched, sourceID)
	return nil
}

func (d *fakeData) MarkExternalIDGone(_ context.Context, kind, source, sourceID string) (int, error) {
	k := key(kind, source, sourceID)
	e, ok := d.ids[k]
	if !ok {
		return 0, nil
	}
	d.clock++
	at := time.Unix(d.clock, 0)
	e.GoneCount++
	e.GoneAt, e.CheckedAt = &at, &at
	d.ids[k] = e
	return e.GoneCount, nil
}

func (d *fakeData) SoftRetireExternalID(_ context.Context, kind, source, sourceID string) error {
	k := key(kind, source, sourceID)
	if e, ok := d.ids[k]; ok && e.RetiredAt == nil {
		at := time.Unix(d.clock, 0)
		e.RetiredAt = &at
		d.ids[k] = e
		d.clearProv(e)
	}
	return nil
}

// clearProv is CatalogDataService.clearProvenance.
func (d *fakeData) clearProv(e external_id.ExternalID) {
	for _, o := range d.ids {
		if o.MediaKind == e.MediaKind && o.MediaID == e.MediaID && o.Source == e.Source && o.SourceID != e.SourceID && o.RetiredAt == nil {
			return
		}
	}
	for k, p := range d.prov {
		if p.MediaKind == e.MediaKind && p.MediaID == e.MediaID && p.Source == e.Source && !p.Locked {
			delete(d.prov, k)
		}
	}
}

func (d *fakeData) RekeyExternalID(_ context.Context, kind, source, from, to string) (bool, error) {
	fk, tk := key(kind, source, from), key(kind, source, to)
	e, ok := d.ids[fk]
	if _, taken := d.ids[tk]; !ok || taken {
		return false, nil
	}
	delete(d.ids, fk)
	e.SourceID, e.GoneCount, e.GoneAt = to, 0, nil
	d.ids[tk] = e
	return true, nil
}

func (d *fakeData) RetireExternalID(_ context.Context, kind, source, sourceID string) (bool, error) {
	k := key(kind, source, sourceID)
	e, ok := d.ids[k]
	delete(d.ids, k)
	if ok {
		d.clearProv(e)
	}
	return ok, nil
}

// MalIDs is not used by the catalog package.
func (d *fakeData) MalIDs(context.Context, string, string) ([]int, error) { return nil, nil }

// RepointOrphanedExternalID moves the row when its title is in d.deleted.
func (d *fakeData) RepointOrphanedExternalID(_ context.Context, e *external_id.ExternalID) (bool, error) {
	k := key(e.MediaKind, e.Source, e.SourceID)
	cur, ok := d.ids[k]
	if !ok || !d.deleted[cur.MediaID] {
		return false, nil
	}
	d.writes++
	d.ids[k] = *e
	return true, nil
}

func (d *fakeData) SourceRecord(_ context.Context, kind, source, id string) (*source_record.SourceRecord, error) {
	if r, ok := d.records[key(kind, source, id)]; ok {
		return &r, nil
	}
	return nil, nil
}

func (d *fakeData) SaveSourceRecord(_ context.Context, r *source_record.SourceRecord) error {
	d.writes++
	c := *r
	if c.FetchedAt.IsZero() {
		c.FetchedAt = time.Now()
	}
	d.records[key(r.MediaKind, r.Source, r.SourceID)] = c
	return nil
}

func (d *fakeData) SourceRecordsForMedia(ctx context.Context, kind, mediaID string) ([]source_record.SourceRecord, error) {
	ids, _ := d.ExternalIDs(ctx, kind, mediaID)
	var out []source_record.SourceRecord
	for _, e := range ids {
		if e.RetiredAt != nil {
			continue // a retired id's record feeds no merge
		}
		if r, ok := d.records[key(kind, e.Source, e.SourceID)]; ok {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Source < out[j].Source })
	return out, nil
}

func (d *fakeData) Provenance(_ context.Context, kind, mediaID string) ([]field_provenance.FieldProvenance, error) {
	var out []field_provenance.FieldProvenance
	for _, p := range d.prov {
		if p.MediaKind == kind && p.MediaID == mediaID {
			out = append(out, p)
		}
	}
	return out, nil
}

func (d *fakeData) SetProvenance(_ context.Context, kind, mediaID, field, source string) error {
	k := key(kind, mediaID, field)
	if p, ok := d.prov[k]; ok && p.Locked {
		return nil
	}
	d.writes++
	d.prov[k] = field_provenance.FieldProvenance{MediaKind: kind, MediaID: mediaID, Field: field, Source: source}
	return nil
}

func (d *fakeData) SetProvenances(ctx context.Context, kind, mediaID string, sources map[string]string) error {
	for field, source := range sources {
		if err := d.SetProvenance(ctx, kind, mediaID, field, source); err != nil {
			return err
		}
	}
	return nil
}

func (d *fakeData) LockField(_ context.Context, kind, mediaID, field, source string, locked bool) error {
	d.prov[key(kind, mediaID, field)] = field_provenance.FieldProvenance{MediaKind: kind, MediaID: mediaID, Field: field, Source: source, Locked: locked}
	return nil
}

func (d *fakeData) provSource(kind taxonomy.MediaKind, id, field string) string {
	return d.prov[key(string(kind), id, field)].Source
}

// fakeMedia is anime/work rows in memory.
type fakeMedia struct {
	rows    map[string]Values
	malIDs  map[int]string
	created []Seed
	updates map[string]map[string]any
	next    int
	// malIDErr fails FindByMalID.
	malIDErr error
}

func newFakeMedia() *fakeMedia {
	return &fakeMedia{rows: map[string]Values{}, malIDs: map[int]string{}, updates: map[string]map[string]any{}}
}

func (m *fakeMedia) FindByMalID(_ context.Context, _ taxonomy.MediaKind, malID int) (string, error) {
	return m.malIDs[malID], m.malIDErr
}

func (m *fakeMedia) Current(_ context.Context, _ taxonomy.MediaKind, id string) (Values, error) {
	row, ok := m.rows[id]
	if !ok {
		return nil, fmt.Errorf("no row %s", id)
	}
	out := Values{}
	for k, v := range row {
		out[k] = v
	}
	return out, nil
}

func (m *fakeMedia) Create(_ context.Context, _ taxonomy.MediaKind, seed Seed) (string, error) {
	m.next++
	id := fmt.Sprintf("new-%d", m.next)
	m.created = append(m.created, seed)
	row := Values{}
	if seed.TitleEn != nil {
		row[FieldTitleEn] = *seed.TitleEn
	}
	if seed.TitleRomaji != nil {
		row[FieldTitleRomaji] = *seed.TitleRomaji
	}
	if seed.TitleJp != nil {
		row[FieldTitleNative] = *seed.TitleJp
	}
	m.rows[id] = row
	return id, nil
}

// Update records the columns; the row is updated through a column->field
// lookup for anime.
func (m *fakeMedia) Update(_ context.Context, kind taxonomy.MediaKind, id string, cols map[string]any) error {
	if m.updates[id] == nil {
		m.updates[id] = map[string]any{}
	}
	for col, v := range cols {
		m.updates[id][col] = v
		for f, c := range columns[kind] {
			if c == col {
				if f == FieldImage {
					v = Image{URL: v.(string)}
				}
				m.rows[id][f] = v
			}
		}
	}
	return nil
}

type fakeTagger struct {
	calls []string
	tags  []taxonomy.SourceTag
}

func (t *fakeTagger) SetSourceTags(_ context.Context, kind taxonomy.MediaKind, mediaID, source string, tags []taxonomy.SourceTag) error {
	t.calls = append(t.calls, fmt.Sprintf("%s/%s/%s", kind, mediaID, source))
	t.tags = tags
	return nil
}

func provRow(mediaID, field, source string) field_provenance.FieldProvenance {
	return field_provenance.FieldProvenance{MediaKind: "anime", MediaID: mediaID, Field: field, Source: source}
}

func quietLog() logger.Logger { return logger.New(logger.LevelError, io.Discard) }

func ptr[T any](v T) *T { return &v }

func animeRecord(id string, malID string) *Record {
	r := &Record{
		Ref:    Ref{Kind: taxonomy.MediaAnime, Source: taxonomy.SourceAniList, SourceID: id},
		URL:    "https://anilist.co/anime/" + id,
		Titles: []Title{{Lang: "romaji", Text: "Romaji " + id}, {Lang: "en", Text: "English " + id}, {Lang: "ja", Text: "ネイティブ"}},
		Format: ptr("TV"),
	}
	if malID != "" {
		r.CrossRefs = []Ref{{Kind: taxonomy.MediaAnime, Source: taxonomy.SourceMyAnimeList, SourceID: malID}}
	}
	return r
}
