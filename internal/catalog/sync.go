package catalog

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// SyncOptions is one sync run.
type SyncOptions struct {
	// Query discovers the titles, unless IDs is set.
	Query DiscoverQuery
	// IDs are the source's ids to fetch (of Query.Kind).
	IDs []string
	// DryRun fetches and maps but writes nothing; the plan is logged.
	DryRun bool
}

// Summary counts a run's titles.
type Summary struct {
	Seen, Unchanged, Created, Matched, Changed, Failed int
}

func (s Summary) String() string {
	return fmt.Sprintf("%d seen: %d created, %d matched (%d with changes), %d unchanged, %d failed",
		s.Seen, s.Created, s.Matched, s.Changed, s.Unchanged, s.Failed)
}

// Syncer runs one source through the pipeline: discover, fetch, store,
// match, merge.
type Syncer struct {
	Source  Source
	Store   *Store
	Matcher *Matcher
	Merger  *Merger
	Log     logger.Logger
	// Progress, when set, hears about each title (the admin panel's
	// per-item progress events).
	Progress TitleProgress
	// Tx, when set, runs each title's sync in one transaction (TxOn).
	// Nil writes through Store, Matcher and Merger directly.
	Tx Tx
}

// TitleProgress follows a sync title by title.
type TitleProgress interface {
	// Begin is called as a title's sync starts. It returns the context to
	// sync it in (log lines written in it belong to the title) and the
	// function to call with how it ended: nil, or the error that failed it.
	Begin(ctx context.Context, rec *Record) (context.Context, func(error))
}

// Run syncs the titles opts selects. It stops early only when the source
// says to (ErrStopRun) or ctx ends; a title that fails is logged and counted.
func (s *Syncer) Run(ctx context.Context, opts SyncOptions) (Summary, error) {
	var sum Summary
	handle := func(f Fetched) error {
		if opts.Query.Limit > 0 && sum.Seen >= opts.Query.Limit {
			return errLimit
		}
		sum.Seen++
		tctx, done := ctx, func(error) {}
		if s.Progress != nil {
			tctx, done = s.Progress.Begin(ctx, f.Record)
		}
		err := s.syncOne(tctx, f, opts.DryRun, &sum)
		if err != nil && ctx.Err() != nil {
			done(ctx.Err())
			return ctx.Err()
		}
		if err != nil {
			sum.Failed++
			s.Log.Warn(tctx, "Could not sync %s: %s", refString(f.Record.Ref), err)
		}
		done(err)
		return nil
	}

	full := func() bool { return opts.Query.Limit > 0 && sum.Seen >= opts.Query.Limit }
	err := s.walk(ctx, opts, handle, full)
	if errors.Is(err, errLimit) {
		err = nil
	}
	return sum, err
}

var errLimit = errors.New("limit reached")

func (s *Syncer) walk(ctx context.Context, opts SyncOptions, handle func(Fetched) error, full func() bool) error {
	kind := opts.Query.Kind
	if len(opts.IDs) > 0 {
		ids := opts.IDs
		if opts.Query.Limit > 0 && len(ids) > opts.Query.Limit {
			ids = ids[:opts.Query.Limit]
		}
		var fetched []Fetched
		if b, ok := s.Source.(BatchFetcher); ok {
			var err error
			if fetched, err = b.FetchBatch(ctx, kind, ids); err != nil {
				return err
			}
		} else {
			for _, id := range ids {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				f, err := s.fetch(ctx, Ref{Kind: kind, Source: s.Source.Name(), SourceID: id})
				if err != nil {
					if errors.Is(err, ErrStopRun) || ctx.Err() != nil {
						return err
					}
					s.Log.Warn(ctx, "Could not fetch %s %s %s: %s", s.Source.Name(), kind, id, err)
					continue
				}
				fetched = append(fetched, f)
			}
		}
		got := map[string]bool{}
		for _, f := range fetched {
			got[f.Record.Ref.SourceID] = true
			if err := handle(f); err != nil {
				return err
			}
		}
		for _, id := range ids {
			if !got[id] {
				s.Log.Warn(ctx, "%s has no %s with id %s", s.Source.Name(), kind, id)
			}
		}
		return nil
	}

	if d, ok := s.Source.(RecordDiscoverer); ok {
		return d.DiscoverRecords(ctx, opts.Query, handle)
	}
	refs, err := s.Source.Discover(ctx, opts.Query)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if full() {
			return nil
		}
		f, err := s.fetch(ctx, ref)
		if err != nil {
			if errors.Is(err, ErrStopRun) || ctx.Err() != nil {
				return err
			}
			s.Log.Warn(ctx, "Could not fetch %s: %s", refString(ref), err)
			continue
		}
		if err := handle(f); err != nil {
			return err
		}
	}
	return nil
}

func (s *Syncer) fetch(ctx context.Context, ref Ref) (Fetched, error) {
	if p, ok := s.Source.(PayloadFetcher); ok {
		return p.FetchPayload(ctx, ref)
	}
	rec, err := s.Source.Fetch(ctx, ref)
	if err != nil {
		return Fetched{}, err
	}
	return Fetched{Record: rec}, nil
}

// syncOne syncs one title. Everything it reads and writes (the match and a
// created row, external_id, the columns, field_provenance, tags,
// source_record) is one transaction when the Syncer has a Tx: one commit
// per title, and a title that fails leaves nothing behind.
func (s *Syncer) syncOne(ctx context.Context, f Fetched, dryRun bool, sum *Summary) error {
	if dryRun {
		_, err := s.syncTitle(ctx, f, true, sum)
		return err
	}
	var synced func()
	err := inTx(ctx, s.Tx, s.repos(), func(r Repos) error {
		var err error
		synced, err = s.on(r).syncTitle(ctx, f, false, sum)
		return err
	})
	if err != nil {
		return err
	}
	if synced != nil {
		synced()
	}
	return nil
}

// repos are the Syncer's own (outside a transaction).
func (s *Syncer) repos() Repos {
	return Repos{Data: s.Store.Data, Media: s.Matcher.Media, Tagger: s.Merger.Tagger}
}

// on is s with its store, matcher and merger on r.
func (s *Syncer) on(r Repos) *Syncer {
	c := *s
	c.Store = &Store{Data: r.Data}
	m := *s.Matcher
	m.Data, m.Media = r.Data, r.Media
	c.Matcher = &m
	c.Merger = s.Merger.on(r)
	return &c
}

// syncTitle is syncOne's work. It returns what to log once the title is
// committed (nil for nothing).
func (s *Syncer) syncTitle(ctx context.Context, f Fetched, dryRun bool, sum *Summary) (func(), error) {
	rec := f.Record
	unchanged, _, err := s.Store.Unchanged(ctx, f)
	if err != nil {
		return nil, err
	}
	if unchanged {
		// Skipped only when the title was matched before: an earlier run
		// that stored the record but failed to match is finished now.
		own, err := s.Store.Data.FindExternalID(ctx, string(rec.Ref.Kind), rec.Ref.Source, rec.Ref.SourceID)
		if err != nil {
			return nil, err
		}
		if own != nil {
			sum.Unchanged++
			s.Log.Debug(ctx, "Unchanged since the last sync: %s (%s %s)", refString(rec.Ref), rec.Ref.Kind, own.MediaID)
			return nil, nil
		}
	}

	match, err := s.Matcher.Match(ctx, rec, dryRun)
	if err != nil {
		return nil, fmt.Errorf("matching: %w", err)
	}
	plan, err := s.Merger.Plan(ctx, rec.Ref.Kind, match.MediaID, rec, match.Created())
	if err != nil {
		return nil, fmt.Errorf("merging: %w", err)
	}
	if match.Created() {
		sum.Created++
	} else {
		sum.Matched++
		if len(plan.Changes) > 0 {
			sum.Changed++
		}
	}

	if dryRun {
		s.logPlan(ctx, rec, match, plan)
		return nil, nil
	}
	if err := s.Merger.Apply(ctx, plan, rec); err != nil {
		return nil, fmt.Errorf("merging: %w", err)
	}
	// Stored last: a run that fails above stores nothing, so the next run
	// does not skip the title as unchanged.
	if err := s.Store.Save(ctx, f); err != nil {
		return nil, fmt.Errorf("storing: %w", err)
	}
	return func() {
		s.Log.Info(ctx, "Synced %s %q: %s %s (%s), %d fields changed",
			refString(rec.Ref), titleOf(rec), rec.Ref.Kind, match.MediaID, howMatched(match), len(plan.Changes))
	}, nil
}

func (s *Syncer) logPlan(ctx context.Context, rec *Record, match *Match, plan *Plan) {
	target := fmt.Sprintf("%s %s (%s)", rec.Ref.Kind, match.MediaID, howMatched(match))
	if match.Created() {
		target = "would create a new " + string(rec.Ref.Kind)
	}
	s.Log.Info(ctx, "[dry-run] %s %q: %s", refString(rec.Ref), titleOf(rec), target)
	for _, c := range plan.Changes {
		s.Log.Info(ctx, "[dry-run]   %s: %s -> %s (%s)", c.Column, Display(c.Old), Display(c.New), c.Source)
	}
	if len(plan.Locked) > 0 {
		s.Log.Info(ctx, "[dry-run]   locked, left alone: %s", strings.Join(plan.Locked, ", "))
	}
	if len(plan.Stale) > 0 {
		s.Log.Info(ctx, "[dry-run]   stale sources demoted: %s", strings.Join(plan.Stale, ", "))
	}
	for _, c := range match.Conflicts {
		s.Log.Info(ctx, "[dry-run]   crossref conflict: %s", c)
	}
	if len(rec.Tags) > 0 {
		s.Log.Info(ctx, "[dry-run]   %d %s tags to the tagger", len(rec.Tags), rec.Ref.Source)
	}
}

func howMatched(m *Match) string {
	switch {
	case m.Created():
		return "created"
	case m.Via != nil && m.By == MatchedByCrossRef:
		return "matched by crossref " + refString(*m.Via)
	}
	return "matched by " + m.By
}

// Title is the record's English title, else its romaji, else its Japanese.
func (r *Record) Title() string { return titleOf(r) }

func titleOf(rec *Record) string {
	for _, lang := range []string{"en", "romaji", "ja"} {
		for _, t := range rec.Titles {
			if t.Lang == lang && t.Text != "" {
				return t.Text
			}
		}
	}
	return ""
}

// Pipeline is the store, matcher and merger every source's sync shares.
type Pipeline struct {
	Store   *Store
	Matcher *Matcher
	Merger  *Merger
	Log     logger.Logger
	// Tx is each title's transaction (TxOn); nil for none.
	Tx Tx
}

// NewPipeline wires the pipeline. tagger may be nil (tags are then skipped).
func NewPipeline(data Data, media MediaStore, tagger taxonomy.Tagger, log logger.Logger) *Pipeline {
	return &Pipeline{
		Store:   &Store{Data: data},
		Matcher: &Matcher{Data: data, Media: media, Log: log},
		Merger:  &Merger{Data: data, Media: media, Tagger: tagger, Log: log},
		Log:     log,
	}
}

// Syncer is the pipeline running src.
func (p *Pipeline) Syncer(src Source) *Syncer {
	return &Syncer{Source: src, Store: p.Store, Matcher: p.Matcher, Merger: p.Merger, Log: p.Log, Tx: p.Tx}
}
