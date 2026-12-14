package catalog

import (
	"context"
	"fmt"
	"sort"

	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// ScrapeMerge is the merge for a source whose scraper writes its own rows
// (MyAnimeList): the scraper finds or creates the title and writes the
// columns nobody else supplies, and hands the merged columns to this, so
// they compete by precedence.go exactly as a Syncer's records do. Locked
// columns are left alone, a column another source owns stays theirs unless
// this source comes first in its list (or the owner is stale), and
// field_provenance records the source wherever it wins.
//
// The scraped record is kept in source_record like any other source's, so
// it goes stale after StaleAfter and the next merge from another source
// still knows this source's values for the columns it does not own.
type ScrapeMerge struct {
	Data   Data
	Merger *Merger
	Store  *Store
	Log    logger.Logger
	// Tx, when set, runs each Merge and SetField in one transaction
	// (TxOn): one commit, and a failure leaves no half-merged title. Nil
	// writes through Data and Merger directly.
	Tx Tx
}

// NewScrapeMerge wires a ScrapeMerge. Its merger has no Tagger: scrapers
// record their tags themselves.
func NewScrapeMerge(data Data, media MediaStore, log logger.Logger) *ScrapeMerge {
	return &ScrapeMerge{
		Data:   data,
		Merger: &Merger{Data: data, Media: media, Log: log, QuietUnreadable: true},
		Store:  &Store{Data: data},
		Log:    log,
	}
}

// MergedColumns is every column of kind the merge decides. A scraper leaves
// these out of its own write to an existing row and passes their values to
// Merge instead.
func MergedColumns(kind taxonomy.MediaKind) []string {
	out := make([]string, 0, len(columns[kind]))
	for _, col := range columns[kind] {
		out = append(out, col)
	}
	sort.Strings(out)
	return out
}

// MergedColumns is the package function, for callers holding an interface.
func (s *ScrapeMerge) MergedColumns(kind taxonomy.MediaKind) []string {
	return MergedColumns(kind)
}

// Merge records rec as the source's answer for mediaID and merges vals (the
// scraper's own values for the merged fields, in the columns' vocabulary)
// into the row. isNew says the scraper has just created the row from these
// values. In order: the external_id row for rec.Ref, the plan and its
// columns and provenance, then source_record.
//
// When external_id already gives rec.Ref to another live title (two workers
// raced on one MAL id, or the scraper matched another way), nothing is
// merged or stored: the record belongs to that title, and filing it here
// would join it to the wrong one. Plan.Foreign names that title: the
// scraper matches by external_id first, so scraping again converges on it.
func (s *ScrapeMerge) Merge(ctx context.Context, mediaID string, rec *Record, vals Values, isNew bool) (*Plan, error) {
	s, err := s.pinned(ctx)
	if err != nil {
		return nil, err
	}
	var plan *Plan
	err = inTitleTx(ctx, s.Tx, s.repos(), s.Log, refString(rec.Ref), func() context.Context { return ctx }, func(r Repos, buf *txLog) error {
		var err error
		plan, err = s.on(r, buf).merge(ctx, mediaID, rec, vals, isNew)
		return err
	})
	if err != nil {
		return nil, err
	}
	if plan.Foreign == "" {
		s.logPlan(ctx, rec.Ref, plan)
	}
	return plan, nil
}

func (s *ScrapeMerge) merge(ctx context.Context, mediaID string, rec *Record, vals Values, isNew bool) (*Plan, error) {
	kind := rec.Ref.Kind
	owner, err := s.link(ctx, mediaID, rec)
	if err != nil {
		return nil, err
	}
	if owner != mediaID {
		return &Plan{Kind: kind, MediaID: mediaID, Provenance: map[string]string{}, Foreign: owner}, nil
	}
	plan, err := s.Merger.PlanValues(ctx, kind, mediaID, Candidate{Source: rec.Ref.Source, Values: vals}, isNew)
	if err != nil {
		return nil, err
	}
	if err := s.Merger.ApplyColumns(ctx, plan); err != nil {
		return nil, err
	}
	if err := s.Store.Save(ctx, Fetched{Record: rec}); err != nil {
		return nil, err
	}
	return plan, nil
}

// SetField merges one field from source into mediaID, leaving every other
// field alone: what a scraper does when it learns one fact about a title
// from another page (the manga page naming the anime adapted from it).
func (s *ScrapeMerge) SetField(ctx context.Context, kind taxonomy.MediaKind, mediaID, source string, f Field, v any) (*Plan, error) {
	s, err := s.pinned(ctx)
	if err != nil {
		return nil, err
	}
	var plan *Plan
	what := fmt.Sprintf("%s %s %s from %s", kind, mediaID, Column(kind, f), source)
	err = inTitleTx(ctx, s.Tx, s.repos(), s.Log, what, func() context.Context { return ctx }, func(r Repos, buf *txLog) error {
		m := s.Merger.on(r, buf)
		var err error
		if plan, err = m.PlanValues(ctx, kind, mediaID, Candidate{Source: source, Values: Values{f: v}, Only: []Field{f}}, false); err != nil {
			return err
		}
		return m.ApplyColumns(ctx, plan)
	})
	if err != nil {
		return nil, err
	}
	s.logPlan(ctx, Ref{Kind: kind, Source: source}, plan)
	return plan, nil
}

// pinned is s with its merger's precedence lists read now, before the
// title's transaction (see Merger.pinned).
func (s *ScrapeMerge) pinned(ctx context.Context) (*ScrapeMerge, error) {
	m, err := s.Merger.pinned(ctx)
	if err != nil || m == s.Merger {
		return s, err
	}
	c := *s
	c.Merger = m
	return &c, nil
}

// repos are the ScrapeMerge's own (outside a transaction).
func (s *ScrapeMerge) repos() Repos {
	return Repos{Data: s.Data, Media: s.Merger.Media}
}

// on is s with its data, merger and store on r, logging through buf.
func (s *ScrapeMerge) on(r Repos, buf *txLog) *ScrapeMerge {
	c := *s
	c.Data = r.Data
	c.Log = held(buf, s.Log)
	c.Merger = s.Merger.on(r, buf)
	c.Store = &Store{Data: r.Data}
	return &c
}

// link records the external_id row for rec.Ref on mediaID. It returns the
// title the row names afterwards: mediaID, or another title that still
// exists (never repointed).
func (s *ScrapeMerge) link(ctx context.Context, mediaID string, rec *Record) (string, error) {
	ref := rec.Ref
	row := &external_id.ExternalID{
		MediaKind: string(ref.Kind), Source: ref.Source, SourceID: ref.SourceID,
		MediaID: mediaID, URL: nonEmpty(rec.URL), MatchedBy: external_id.MatchedSource,
	}
	inserted, err := s.Data.LinkExternalID(ctx, row)
	if err != nil {
		return "", err
	}
	if inserted {
		return mediaID, nil
	}
	e, err := s.Data.FindExternalID(ctx, string(ref.Kind), ref.Source, ref.SourceID)
	if err != nil {
		return "", err
	}
	if e == nil || e.MediaID == mediaID {
		return mediaID, nil
	}
	// A row naming a deleted title is moved here, so the source's record
	// attaches to the live title. A row naming a live title is never
	// repointed.
	moved, err := s.Data.RepointOrphanedExternalID(ctx, row)
	if err != nil {
		return "", err
	}
	if moved {
		s.Log.Info(ctx, "Repointed %s from deleted %s %s to %s", refString(ref), ref.Kind, e.MediaID, mediaID)
		return mediaID, nil
	}
	s.Log.Info(ctx, "%s is %s %s in external_id, not %s: its record and merged fields stay with %s; the next scrape matches it",
		refString(ref), ref.Kind, e.MediaID, mediaID, e.MediaID)
	return e.MediaID, nil
}

func (s *ScrapeMerge) logPlan(ctx context.Context, ref Ref, plan *Plan) {
	for _, c := range plan.Changes {
		s.Log.Debug(ctx, "Merged %s %s.%s from %s", plan.Kind, plan.MediaID, c.Column, c.Source)
	}
	if len(plan.Locked) > 0 {
		s.Log.Debug(ctx, "Locked on %s %s, left alone: %v", plan.Kind, plan.MediaID, plan.Locked)
	}
}
