package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// Change is one column the merge sets.
type Change struct {
	Field    Field
	Column   string
	Old, New any
	Source   string
}

// Plan is what a merge would do to one title.
type Plan struct {
	Kind    taxonomy.MediaKind
	MediaID string
	Changes []Change
	// Provenance is column -> source for every field the merge decided,
	// written whether or not the value changed (a column first attributed).
	Provenance map[string]string
	// Locked columns were skipped.
	Locked []string
	// Stale sources were demoted.
	Stale []string
}

// Merger builds anime/work rows field by field from every source's record of
// a title, by the lists in precedence.go.
type Merger struct {
	Data  Data
	Media MediaStore
	// Tagger receives the record's tags after the merge; nil skips tags.
	Tagger taxonomy.Tagger
	Log    logger.Logger
	Now    func() time.Time
}

func (m *Merger) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// Plan works out the merge of rec into mediaID (empty for a title a dry run
// would create). isNew says the row was just created from rec, so its values
// are rec's source's rather than MAL's.
func (m *Merger) Plan(ctx context.Context, kind taxonomy.MediaKind, mediaID string, rec *Record, isNew bool) (*Plan, error) {
	plan := &Plan{Kind: kind, MediaID: mediaID, Provenance: map[string]string{}}
	current := Values{}
	prov := map[string]struct {
		source string
		locked bool
	}{}
	cands := map[string]Values{}
	fetched := map[string]time.Time{}

	resolveWork := func(ctx context.Context, ref Ref) (string, error) {
		e, err := m.Data.FindExternalID(ctx, string(taxonomy.MediaWork), ref.Source, ref.SourceID)
		if err != nil || e == nil {
			return "", err
		}
		return e.MediaID, nil
	}

	if mediaID != "" {
		var err error
		if current, err = m.Media.Current(ctx, kind, mediaID); err != nil {
			return nil, err
		}
		rows, err := m.Data.Provenance(ctx, string(kind), mediaID)
		if err != nil {
			return nil, err
		}
		for _, p := range rows {
			prov[p.Field] = struct {
				source string
				locked bool
			}{p.Source, p.Locked}
		}
		stored, err := m.Data.SourceRecordsForMedia(ctx, string(kind), mediaID)
		if err != nil {
			return nil, err
		}
		for _, sr := range stored {
			if sr.Source == rec.Ref.Source {
				continue // the record being merged replaces it
			}
			if _, seen := cands[sr.Source]; seen {
				continue
			}
			var other Record
			if err := json.Unmarshal([]byte(sr.Record), &other); err != nil {
				m.Log.Warn(ctx, "Unreadable %s record %s for %s %s: %s", sr.Source, sr.SourceID, kind, mediaID, err)
				continue
			}
			vals, err := RecordValues(ctx, kind, &other, resolveWork)
			if err != nil {
				return nil, err
			}
			cands[sr.Source] = vals
			fetched[sr.Source] = sr.FetchedAt
		}
	}

	vals, err := RecordValues(ctx, kind, rec, resolveWork)
	if err != nil {
		return nil, err
	}
	cands[rec.Ref.Source] = vals
	fetched[rec.Ref.Source] = m.now()

	stale := map[string]bool{}
	for src, at := range fetched {
		if m.now().Sub(at) > StaleAfter {
			stale[src] = true
			plan.Stale = append(plan.Stale, src)
		}
	}
	sort.Strings(plan.Stale)

	rowDefault := taxonomy.SourceMyAnimeList
	if isNew {
		rowDefault = rec.Ref.Source
	}

	for _, f := range Fields {
		col := Column(kind, f)
		if col == "" {
			continue
		}
		p, hasProv := prov[col]
		if p.locked {
			plan.Locked = append(plan.Locked, col)
			continue
		}
		rowSrc := rowDefault
		if hasProv && p.source != "" {
			rowSrc = p.source
		}
		value := func(src string) (any, bool) {
			if v, ok := cands[src][f]; ok {
				return v, true
			}
			if src == rowSrc {
				if v, ok := current[f]; ok {
					return v, true
				}
			}
			return nil, false
		}

		var winSrc string
		var winVal any
		if f == FieldImage {
			winSrc, winVal = bestImage(cands, rowSrc, current[FieldImage])
		} else {
			list := order(kind, f, stale)
			for _, src := range list {
				if v, ok := value(src); ok {
					if _, partial := v.(PartialDate); partial {
						continue
					}
					winSrc, winVal = src, v
					break
				}
			}
			// A date known only to the month fills an empty column, when no
			// source has the full date.
			if winVal == nil && current[f] == nil && (f == FieldStartDate || f == FieldEndDate) {
				for _, src := range list {
					if v, ok := value(src); ok {
						winSrc, winVal = src, v
						break
					}
				}
			}
		}
		if winVal == nil {
			continue
		}
		changed := !sameValue(winVal, current[f])
		if changed {
			plan.Changes = append(plan.Changes, Change{Field: f, Column: col, Old: current[f], New: winVal, Source: winSrc})
		}
		if changed || !hasProv || p.source != winSrc {
			plan.Provenance[col] = winSrc
		}
	}
	return plan, nil
}

// bestImage is the widest image any source has; the current one is kept on a
// tie. The current image's width is its source's nominal width.
func bestImage(cands map[string]Values, rowSrc string, current any) (string, any) {
	var bestSrc string
	var best Image
	if img, ok := current.(Image); ok {
		if img.Width == 0 {
			img.Width = nominalImageWidth[rowSrc]
		}
		bestSrc, best = rowSrc, img
	}
	sources := make([]string, 0, len(cands))
	for s := range cands {
		sources = append(sources, s)
	}
	sort.Strings(sources)
	for _, s := range sources {
		img, ok := cands[s][FieldImage].(Image)
		if !ok {
			continue
		}
		if best.URL == "" || img.Width > best.Width {
			bestSrc, best = s, img
		}
	}
	if best.URL == "" {
		return "", nil
	}
	return bestSrc, best
}

// Apply writes a plan: the columns, then field_provenance, then the record's
// tags through the Tagger (when one is set).
func (m *Merger) Apply(ctx context.Context, plan *Plan, rec *Record) error {
	if plan.MediaID == "" {
		return fmt.Errorf("merge of %s has no title to write to", refString(rec.Ref))
	}
	cols := map[string]any{}
	for _, c := range plan.Changes {
		cols[c.Column] = columnValue(c.New)
	}
	if err := m.Media.Update(ctx, plan.Kind, plan.MediaID, cols); err != nil {
		return err
	}
	keys := make([]string, 0, len(plan.Provenance))
	for col := range plan.Provenance {
		keys = append(keys, col)
	}
	sort.Strings(keys)
	for _, col := range keys {
		if err := m.Data.SetProvenance(ctx, string(plan.Kind), plan.MediaID, col, plan.Provenance[col]); err != nil {
			return err
		}
	}
	if m.Tagger != nil {
		if err := m.Tagger.SetSourceTags(ctx, plan.Kind, plan.MediaID, rec.Ref.Source, rec.Tags); err != nil {
			return fmt.Errorf("tags: %w", err)
		}
	}
	return nil
}
