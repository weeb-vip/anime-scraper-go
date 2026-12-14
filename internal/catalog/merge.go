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
	// Foreign is set by ScrapeMerge when external_id gives the record's
	// source id to this other live title: nothing was merged or stored.
	Foreign string
}

// Merger builds anime/work rows field by field from every source's record of
// a title, by the precedence lists (field_precedence over precedence.go).
type Merger struct {
	Data  Data
	Media MediaStore
	// Precedence is the lists to merge by (a PrecedenceCache over
	// field_precedence); nil merges by the compiled defaults.
	Precedence PrecedenceSource
	// Tagger receives the record's tags after the merge; nil skips tags.
	Tagger taxonomy.Tagger
	Log    logger.Logger
	Now    func() time.Time
	// QuietUnreadable logs an unreadable stored record at Info instead of
	// Warn: inside a scrape item a Warn makes the item partial, for a record
	// the scrape did not write.
	QuietUnreadable bool
}

func (m *Merger) precedences(ctx context.Context) (Precedences, error) {
	if m.Precedence == nil {
		return nil, nil // the defaults
	}
	return m.Precedence.Get(ctx)
}

// pinned is m merging by the lists as they are now. Callers take it before
// a title's transaction opens: reading field_precedence needs a pool
// connection of its own, and one taken inside the transaction can wait
// forever on a pool every title's transaction holds.
func (m *Merger) pinned(ctx context.Context) (*Merger, error) {
	if m.Precedence == nil {
		return m, nil
	}
	if _, fixed := m.Precedence.(Precedences); fixed {
		return m, nil
	}
	p, err := m.Precedence.Get(ctx)
	if err != nil {
		return nil, err
	}
	c := *m
	c.Precedence = p
	return &c, nil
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
	vals, err := RecordValues(ctx, kind, rec, m.resolveWork)
	if err != nil {
		return nil, err
	}
	return m.PlanValues(ctx, kind, mediaID, Candidate{Source: rec.Ref.Source, Values: vals}, isNew)
}

// Candidate is one source's values for a title, already in the columns'
// vocabulary.
type Candidate struct {
	Source string
	Values Values
	// Only limits the merge to these fields; empty means every field. A
	// scraper setting one column (MAL's source work, found from the manga
	// side) leaves the rest alone.
	Only []Field
}

func (c Candidate) decides(f Field) bool {
	if len(c.Only) == 0 {
		return true
	}
	for _, o := range c.Only {
		if o == f {
			return true
		}
	}
	return false
}

func (m *Merger) resolveWork(ctx context.Context, ref Ref) (string, error) {
	e, err := m.Data.FindExternalID(ctx, string(taxonomy.MediaWork), ref.Source, ref.SourceID)
	if err != nil || e == nil || e.Retired() {
		return "", err // a retired id matches nothing (scraper-api resolves the same way)
	}
	return e.MediaID, nil
}

// PlanValues is Plan for values a caller has mapped itself: a scraper that
// writes its own rows (MAL) competes through the same rules with exactly the
// values it parsed, rather than through a Record round trip.
func (m *Merger) PlanValues(ctx context.Context, kind taxonomy.MediaKind, mediaID string, cand Candidate, isNew bool) (*Plan, error) {
	plan := &Plan{Kind: kind, MediaID: mediaID, Provenance: map[string]string{}}
	current := Values{}
	prov := map[string]struct {
		source string
		locked bool
	}{}
	cands := map[string]Values{}
	fetched := map[string]time.Time{}
	// live is every source with a readable record for the title through a
	// live external_id (plus the one being merged): an unreadable record
	// supports nothing. scraper-api's title view decides the same way.
	live := map[string]bool{cand.Source: true}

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
			if sr.Source == cand.Source {
				continue // the values being merged replace it
			}
			if _, seen := cands[sr.Source]; seen {
				continue
			}
			var other Record
			if err := json.Unmarshal([]byte(sr.Record), &other); err != nil {
				log := m.Log.Warn
				if m.QuietUnreadable {
					log = m.Log.Info
				}
				log(ctx, "Unreadable %s record %s for %s %s: %s", sr.Source, sr.SourceID, kind, mediaID, err)
				continue
			}
			vals, err := RecordValues(ctx, kind, &other, m.resolveWork)
			if err != nil {
				return nil, err
			}
			cands[sr.Source] = vals
			fetched[sr.Source] = sr.FetchedAt
			live[sr.Source] = true
		}
	}

	cands[cand.Source] = cand.Values
	fetched[cand.Source] = m.now()

	stale := map[string]bool{}
	for src, at := range fetched {
		if m.now().Sub(at) > StaleAfter {
			stale[src] = true
			plan.Stale = append(plan.Stale, src)
		}
	}
	sort.Strings(plan.Stale)

	// One read of the lists per title: every field is decided by the same.
	prec, err := m.precedences(ctx)
	if err != nil {
		return nil, err
	}

	rowDefault := taxonomy.SourceMyAnimeList
	if isNew {
		rowDefault = cand.Source
	}

	for _, f := range Fields {
		col := Column(kind, f)
		if col == "" || !cand.decides(f) {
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
		// The row's value stands for rowSrc only while rowSrc still has a
		// live record for the title. A source whose id was retired or
		// removed is no candidate: otherwise its last value would win on
		// precedence forever. MAL is exempt: the MAL scraper writes its own
		// row values (and older titles have no MAL record stored).
		rowLive := live[rowSrc] || rowSrc == taxonomy.SourceMyAnimeList
		value := func(src string) (any, bool) {
			if v, ok := cands[src][f]; ok {
				return v, true
			}
			if src == rowSrc && rowLive {
				if v, ok := current[f]; ok {
					return v, true
				}
			}
			return nil, false
		}

		var winSrc string
		var winVal any
		if f == FieldImage {
			var cur any
			if rowLive {
				cur = current[FieldImage]
			}
			winSrc, winVal = bestImage(cands, rowSrc, cur, cand.Source)
		} else {
			list := prec.order(kind, f, stale)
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
// tie. The current image's width is its source's nominal width. When the
// source that supplied the current image is the one being merged now (fresh)
// and has an image, that image stands in for the current one (MAL moving a
// title's picture to a new URL replaces the old URL rather than tying with
// it). A stored record of the owner is not fresh: it may be older than the
// row.
func bestImage(cands map[string]Values, rowSrc string, current any, fresh string) (string, any) {
	var bestSrc string
	var best Image
	if _, has := cands[rowSrc][FieldImage].(Image); has && rowSrc == fresh {
		current = nil
	}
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
// tags through the Tagger (when one is set). It does not open a transaction:
// the Syncer runs it inside the title's.
func (m *Merger) Apply(ctx context.Context, plan *Plan, rec *Record) error {
	if plan.MediaID == "" {
		return fmt.Errorf("merge of %s has no title to write to", refString(rec.Ref))
	}
	if err := m.ApplyColumns(ctx, plan); err != nil {
		return err
	}
	if m.Tagger != nil {
		if err := m.Tagger.SetSourceTags(ctx, plan.Kind, plan.MediaID, rec.Ref.Source, rec.Tags); err != nil {
			return fmt.Errorf("tags: %w", err)
		}
	}
	return nil
}

// ApplyColumns writes a plan's columns and field_provenance, without tags.
func (m *Merger) ApplyColumns(ctx context.Context, plan *Plan) error {
	if plan.MediaID == "" {
		return fmt.Errorf("merge into %s has no title to write to", plan.Kind)
	}
	cols := map[string]any{}
	for _, c := range plan.Changes {
		cols[c.Column] = columnValue(c.New)
	}
	if err := m.Media.Update(ctx, plan.Kind, plan.MediaID, cols); err != nil {
		return err
	}
	if len(plan.Provenance) == 0 {
		return nil
	}
	// One statement for every field (a locked one is left as it is).
	return m.Data.SetProvenances(ctx, string(plan.Kind), plan.MediaID, plan.Provenance)
}
