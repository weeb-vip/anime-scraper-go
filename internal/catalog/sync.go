package catalog

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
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
	// MaxRead caps the records read (0: no cap). For a match-only source
	// Query.Limit counts titles that are ours, so a walk through a catalog
	// that is mostly not ours can be bounded with this.
	MaxRead int
}

// Summary counts a run's titles.
type Summary struct {
	Seen, Unchanged, Created, Matched, Changed, Failed int
	// Unmatched are a match-only source's records that matched none of ours.
	Unmatched int
}

func (s Summary) String() string {
	out := fmt.Sprintf("%d seen: %d created, %d matched (%d with changes), %d unchanged, %d failed",
		s.Seen, s.Created, s.Matched, s.Changed, s.Unchanged, s.Failed)
	if s.Unmatched > 0 {
		out += fmt.Sprintf(", %d not ours (skipped)", s.Unmatched)
	}
	return out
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
	// Tx, when set, runs each title's writes in one transaction (TxOn):
	// the sync of a fetched title, and the gone/moved bookkeeping of one
	// that could not be fetched. Nil writes through Store, Matcher and
	// Merger directly.
	Tx Tx

	// One run's tally of tries and retirements, for the retirement circuit
	// breaker (see fetchFailed), and of fetches that failed.
	attempts, gone, goneInRow, fetchFailures int
}

const (
	// maxGoneInRow "gone" answers in a row stop the run: a source that
	// suddenly says every id is gone is more likely broken than right.
	maxGoneInRow = 5
	// goneShareMin tries in, "gone" answers above one in goneShareDiv of
	// them stop the run too.
	goneShareMin = 20
	goneShareDiv = 10
)

// TitleProgress follows a sync title by title.
type TitleProgress interface {
	// Begin is called as a title's sync starts. It returns the context to
	// sync it in (log lines written in it belong to the title) and the
	// function to call with how it ended: nil, or the error that failed it.
	Begin(ctx context.Context, rec *Record) (context.Context, func(error))
}

// ExpectProgress is a TitleProgress that also hears how many titles the
// run expects in all (the run.expected progress event).
type ExpectProgress interface {
	Expect(n int, more bool)
}

// expecter is what the walk reports expected titles to: p's Expect, capped
// at limit, or nil when p does not take them.
func expecter(p TitleProgress, limit int) func(n int, more bool) {
	e, ok := p.(ExpectProgress)
	if !ok {
		return nil
	}
	return func(n int, more bool) {
		if limit > 0 && n >= limit {
			n, more = limit, false
		}
		e.Expect(n, more)
	}
}

// Run syncs the titles opts selects. It stops early only when the source
// says to (ErrStopRun) or ctx ends; a title that fails is logged and counted.
func (s *Syncer) Run(ctx context.Context, opts SyncOptions) (Summary, error) {
	var sum Summary
	s.attempts, s.gone, s.goneInRow, s.fetchFailures = 0, 0, 0, 0
	matchOnly := s.matchOnly()
	unmapped := 0
	// ours is the titles that count against Query.Limit: every title, or
	// for a match-only source the ones that are ours (not skipped, and not
	// records that could not even be read).
	ours := func() int {
		if matchOnly {
			return sum.Seen - sum.Unmatched - unmapped
		}
		return sum.Seen
	}
	full := func() bool {
		return (opts.Query.Limit > 0 && ours() >= opts.Query.Limit) ||
			(opts.MaxRead > 0 && sum.Seen >= opts.MaxRead)
	}
	handle := func(f Fetched) error {
		if full() {
			return errLimit
		}
		sum.Seen++
		s.attempts++
		s.goneInRow = 0
		if f.Err != nil {
			// The source read it but could not map it: nothing says whether
			// it is ours, so it fails alone, outside any item.
			unmapped++
			sum.Failed++
			s.Log.Warn(ctx, "Could not map %s: %s", refString(f.Record.Ref), f.Err)
			return nil
		}
		// The title's progress item starts once the sync knows the title is
		// ours (see syncOne); a title skipped as not ours sends none.
		tctx, done, started := ctx, func(error) {}, false
		begin := func() context.Context {
			if !started {
				started = true
				if s.Progress != nil {
					tctx, done = s.Progress.Begin(ctx, f.Record)
				}
			}
			return tctx
		}
		err := s.syncOne(ctx, f, opts.DryRun, &sum, begin)
		if !started && err == nil {
			return nil
		}
		if matchOnly && !opts.DryRun {
			// Tried, whatever came of it: the least recently tried ids are
			// synced first (MangaUpdates), so this one moves to the back.
			// The source answered with the title, so it is not gone. After
			// the title's transaction, so a failed touch (a Warn) never
			// undoes a good merge.
			s.touch(ctx, f.Record.Ref, true)
		}
		begin() // a title that failed before it was known not to be ours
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

	walkOpts := opts
	if !matchOnly {
		// A match-only source skips the records that are not ours, and a
		// fetch that fails or answers "gone" is no item either: no count of
		// what it reads is a count of its items.
		walkOpts.Query.Expect = expecter(s.Progress, opts.Query.Limit)
	}
	if matchOnly && s.recordDiscoverer() {
		// The walk reads until full() says enough titles were ours; the
		// source's own cap would count records read instead.
		walkOpts.Query.Limit = 0
	}
	err := s.walk(ctx, walkOpts, handle, full)
	if errors.Is(err, errLimit) {
		err = nil
	}
	// Ids the source could not give us failed too (the run exits non-zero);
	// a retirement or a first "gone" answer is not a failure.
	sum.Failed += s.fetchFailures
	return sum, err
}

var errLimit = errors.New("limit reached")

func (s *Syncer) walk(ctx context.Context, opts SyncOptions, handle func(Fetched) error, full func() bool) error {
	kind := opts.Query.Kind
	if len(opts.IDs) > 0 {
		ids := opts.IDs
		if opts.Query.Limit > 0 && len(ids) > opts.Query.Limit && !s.matchOnly() {
			ids = ids[:opts.Query.Limit]
		}
		if b, ok := s.Source.(BatchFetcher); ok {
			fetched, err := b.FetchBatch(ctx, kind, ids)
			if err != nil {
				return err
			}
			if opts.Query.Expect != nil {
				// Every title fetched is an item; an id the source has no
				// title for, or one it could not map, is not.
				n := 0
				for _, f := range fetched {
					if f.Err == nil {
						n++
					}
				}
				opts.Query.Expect(n, false)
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
		// One at a time, each handled as it comes, so a limit (which for a
		// match-only source counts titles that are ours) stops the fetching.
		for _, id := range ids {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if full() {
				return nil
			}
			ref := Ref{Kind: kind, Source: s.Source.Name(), SourceID: id}
			if err := s.fetchOne(ctx, ref, opts.DryRun, handle); err != nil {
				return err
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
		if err := s.fetchOne(ctx, ref, opts.DryRun, handle); err != nil {
			return err
		}
	}
	return nil
}

// fetchOne fetches one id and hands it on. A match-only source that
// answers with a merged id's title has the id's row moved to the new id
// (when no row has that id yet) and the answer is synced as that id.
func (s *Syncer) fetchOne(ctx context.Context, ref Ref, dryRun bool, handle func(Fetched) error) error {
	f, err := s.fetch(ctx, ref)
	var moved *MovedError
	if errors.As(err, &moved) && s.matchOnly() && !dryRun {
		return s.movedTo(ctx, ref, moved, handle)
	}
	if err != nil {
		if errors.Is(err, ErrStopRun) || ctx.Err() != nil {
			return err
		}
		return s.fetchFailed(ctx, ref, err, dryRun)
	}
	return handle(f)
}

// movedTo handles an id the source answered for with another id's title
// (a merged series). The id's row moves to the new id; when the new id has
// a row already (live or retired), the old row is retired instead, as a
// duplicate of it. With no row for the old id (--ids naming one we never
// linked) there is nothing to move. Either way the answer is then synced
// as the new id.
func (s *Syncer) movedTo(ctx context.Context, ref Ref, moved *MovedError, handle func(Fetched) error) error {
	to := moved.Fetched.Record.Ref
	kind := string(ref.Kind)
	// The move is one transaction of its own, before the new id's sync: it
	// is a fact about the source's ids and stands even when that sync fails.
	var row *external_id.ExternalID
	var rekeyed bool
	err := inTx(ctx, s.Tx, s.repos(), func(r Repos) error {
		row, rekeyed = nil, false
		var err error
		if row, err = r.Data.FindExternalID(ctx, kind, ref.Source, ref.SourceID); err != nil || row == nil || row.Retired() {
			return err
		}
		if rekeyed, err = r.Data.RekeyExternalID(ctx, kind, ref.Source, ref.SourceID, to.SourceID); err != nil || rekeyed {
			return err
		}
		// The new id has a row already: the old one is a duplicate of it.
		return r.Data.SoftRetireExternalID(ctx, kind, ref.Source, ref.SourceID)
	})
	if err != nil {
		return s.fetchFailed(ctx, ref, fmt.Errorf("%w: %w", moved, err), false)
	}
	switch {
	case row == nil:
		s.Log.Info(ctx, "%s answers as %s (merged); no row of ours to move", refString(ref), refString(to))
	case row.Retired():
		s.Log.Info(ctx, "%s answers as %s (merged); its row is retired", refString(ref), refString(to))
	case rekeyed:
		s.Log.Info(ctx, "Moved %s to %s on %s %s: the source merged it into that id", refString(ref), refString(to), ref.Kind, row.MediaID)
	default:
		s.Log.Info(ctx, "Retired %s on %s %s: the source merged it into %s, which has a row already", refString(ref), ref.Kind, row.MediaID, refString(to))
	}
	return handle(moved.Fetched)
}

// fetchFailed handles an id the source could not give us. A match-only
// source's id is one of ours (its external_id row is what listed it).
//
// When the source says the id is gone, one answer is not believed: it is
// counted (gone_count), and only a second "gone" in a row (a successful
// fetch in between resets the count) retires the row. Retiring is soft:
// the row stays, marked, so the crosswalk does not link the id again.
//
// Every "gone" answer, the first ones too, counts toward a circuit breaker
// checked before anything is marked: the maxGoneInRow-th in a row, or one
// that puts them above one in goneShareDiv of at least goneShareMin tries,
// stops the run with ErrStopRun. An outage that answers 404 for everything
// so marks a few ids once and retires none.
//
// Any other failure is a failed title (counted in the summary) and the
// attempt is recorded, so the id moves to the back of the queue.
func (s *Syncer) fetchFailed(ctx context.Context, ref Ref, err error, dryRun bool) error {
	s.attempts++
	if !errors.Is(err, ErrGone) || !s.matchOnly() || dryRun {
		s.goneInRow = 0
		s.fetchFailures++
		s.Log.Warn(ctx, "Could not fetch %s: %s", refString(ref), err)
		if s.matchOnly() && !dryRun {
			s.touch(ctx, ref, false)
		}
		return nil
	}
	s.gone++
	s.goneInRow++
	switch {
	case s.goneInRow >= maxGoneInRow:
		return fmt.Errorf("%w: %d %s ids in a row answered as gone; the source may be failing, not the ids (nothing marked for %s)", ErrStopRun, s.goneInRow, ref.Source, refString(ref))
	case s.attempts >= goneShareMin && s.gone*goneShareDiv > s.attempts:
		return fmt.Errorf("%w: %d of %d %s ids answered as gone; the source may be failing, not the ids (nothing marked for %s)", ErrStopRun, s.gone, s.attempts, ref.Source, refString(ref))
	}
	// Looking the row up, counting the answer and retiring it are one
	// transaction: a retirement that fails leaves the count as it was, so
	// the next "gone" tries again.
	kind := string(ref.Kind)
	var row *external_id.ExternalID
	var n int
	// failed is the step whose statement failed; "" when every step
	// succeeded and the transaction itself (BEGIN or COMMIT) did not.
	var failed string
	terr := inTx(ctx, s.Tx, s.repos(), func(r Repos) error {
		row, n, failed = nil, 0, ""
		var err error
		if row, err = r.Data.FindExternalID(ctx, kind, ref.Source, ref.SourceID); err != nil {
			failed = "lookup"
			return err
		}
		if row == nil || row.Retired() {
			return nil
		}
		if n, err = r.Data.MarkExternalIDGone(ctx, kind, ref.Source, ref.SourceID); err != nil {
			failed = "mark"
			return err
		}
		if n < 2 {
			return nil
		}
		if err = r.Data.SoftRetireExternalID(ctx, kind, ref.Source, ref.SourceID); err != nil {
			failed = "retire"
		}
		return err
	})
	if terr != nil {
		s.fetchFailures++
		switch failed {
		case "lookup":
			s.Log.Warn(ctx, "Could not fetch %s: %s; and could not look up its row: %s", refString(ref), err, terr)
		case "mark":
			s.Log.Warn(ctx, "Could not record that %s is gone at the source: %s", refString(ref), terr)
		case "retire":
			s.Log.Warn(ctx, "Could not retire %s (gone at the source): %s", refString(ref), terr)
		default:
			s.Log.Warn(ctx, "Could not record that %s is gone at the source: its transaction failed, nothing was recorded: %s", refString(ref), terr)
		}
		return nil
	}
	if row == nil || row.Retired() {
		s.Log.Info(ctx, "%s no longer exists at the source (no live row to retire)", refString(ref))
		return nil
	}
	if n < 2 {
		s.Log.Info(ctx, "%s (%s %s) answered as gone; retired if it is gone again next time", refString(ref), ref.Kind, row.MediaID)
		return nil
	}
	s.Log.Info(ctx, "Retired %s from %s %s: the source answered it is gone %d times in a row", refString(ref), ref.Kind, row.MediaID, n)
	return nil
}

// touch records that the sync tried ref (external_id.checked_at); fetched
// (the source answered with the title) also resets its gone count.
func (s *Syncer) touch(ctx context.Context, ref Ref, fetched bool) {
	if err := s.Store.Data.TouchExternalID(ctx, string(ref.Kind), ref.Source, ref.SourceID, fetched); err != nil {
		s.Log.Warn(ctx, "Could not record the attempt at %s: %s", refString(ref), err)
	}
}

func (s *Syncer) recordDiscoverer() bool {
	_, ok := s.Source.(RecordDiscoverer)
	return ok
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

// syncOne syncs one fetched title. begin starts the title's progress item
// and returns the context to log in: at once for a source that creates
// titles (every title is acted on), and for a match-only source only once
// the title is known to be ours, so the many records of a catalog like
// MangaDex that are not ours send no item at all.
//
// Everything it reads and writes (the match and a created row, external_id
// links and replacements, the columns, field_provenance, tags,
// source_record) is one transaction when the Syncer has a Tx: one commit
// per title, and a title that fails leaves nothing behind. Its counts reach
// sum, and its log lines the log, only once it committed (see inTitleTx).
func (s *Syncer) syncOne(ctx context.Context, f Fetched, dryRun bool, sum *Summary, begin func() context.Context) error {
	if dryRun {
		return s.Merger.withPrecedence(ctx, false, func(m *Merger) error {
			return s.withMerger(m).syncTitle(ctx, f, true, sum, begin)
		})
	}
	var title Summary
	// The precedence lists only once the title reaches a merge, never read
	// inside its transaction (see Merger.withPrecedence).
	err := s.Merger.withPrecedence(ctx, s.Tx != nil, func(m *Merger) error {
		ws := s.withMerger(m)
		return inTitleTx(ctx, ws.Tx, ws.repos(), ws.Log, refString(f.Record.Ref), begin, func(r Repos, buf *txLog) error {
			title = Summary{}
			return ws.on(r, buf).syncTitle(ctx, f, false, &title, begin)
		})
	})
	if err != nil {
		return err
	}
	sum.add(title)
	return nil
}

func (s *Summary) add(o Summary) {
	s.Seen += o.Seen
	s.Unchanged += o.Unchanged
	s.Created += o.Created
	s.Matched += o.Matched
	s.Changed += o.Changed
	s.Failed += o.Failed
	s.Unmatched += o.Unmatched
}

// withMerger is s merging through m.
func (s *Syncer) withMerger(m *Merger) *Syncer {
	if m == s.Merger {
		return s
	}
	c := *s
	c.Merger = m
	return &c
}

// repos are the Syncer's own (outside a transaction).
func (s *Syncer) repos() Repos {
	return Repos{Data: s.Store.Data, Media: s.Matcher.Media, Tagger: s.Merger.Tagger}
}

// on is s with its store, matcher and merger on r, logging through buf.
func (s *Syncer) on(r Repos, buf *txLog) *Syncer {
	c := *s
	c.Log = held(buf, s.Log)
	c.Store = &Store{Data: r.Data}
	m := *s.Matcher
	m.Data, m.Media = r.Data, r.Media
	m.Log = held(buf, s.Matcher.Log)
	c.Matcher = &m
	c.Merger = s.Merger.on(r, buf)
	return &c
}

// syncTitle is syncOne's work, counting into sum.
func (s *Syncer) syncTitle(ctx context.Context, f Fetched, dryRun bool, sum *Summary, begin func() context.Context) error {
	rec := f.Record
	matchOnly := s.matchOnly()
	if !matchOnly {
		ctx = begin()
	}
	unchanged, _, err := s.Store.Unchanged(ctx, f)
	if err != nil {
		return err
	}
	if unchanged {
		// Skipped only when the title was matched before: an earlier run
		// that stored the record but failed to match is finished now.
		own, err := s.Store.Data.FindExternalID(ctx, string(rec.Ref.Kind), rec.Ref.Source, rec.Ref.SourceID)
		if err != nil {
			return err
		}
		if own != nil {
			if matchOnly {
				ctx = begin()
			}
			sum.Unchanged++
			s.Log.Debug(ctx, "Unchanged since the last sync: %s (%s %s)", refString(rec.Ref), rec.Ref.Kind, own.MediaID)
			return nil
		}
	}

	match, err := s.match(ctx, rec, dryRun, begin)
	if err != nil {
		return fmt.Errorf("matching: %w", err)
	}
	if match.Unmatched() {
		// Not one of ours: nothing is stored (a catalog like MangaDex lists
		// far more than we carry).
		sum.Unmatched++
		s.Log.Debug(ctx, "Not one of ours, skipped: %s %q", refString(rec.Ref), titleOf(rec))
		return nil
	}
	if matchOnly {
		ctx = begin()
	}
	plan, err := s.Merger.Plan(ctx, rec.Ref.Kind, match.MediaID, rec, match.Created())
	if err != nil {
		return fmt.Errorf("merging: %w", err)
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
		return nil
	}
	if err := s.Merger.Apply(ctx, plan, rec); err != nil {
		return fmt.Errorf("merging: %w", err)
	}
	// Stored last: a run that fails above stores nothing, so the next run
	// does not skip the title as unchanged.
	if err := s.Store.Save(ctx, f); err != nil {
		return fmt.Errorf("storing: %w", err)
	}
	s.Log.Info(ctx, "Synced %s %q: %s %s (%s), %d fields changed",
		refString(rec.Ref), titleOf(rec), rec.Ref.Kind, match.MediaID, howMatched(match), len(plan.Changes))
	return nil
}

func (s *Syncer) matchOnly() bool {
	mo, ok := s.Source.(MatchOnly)
	return ok && mo.MatchOnly()
}

// match finds the title; for a match-only source the matcher begins the
// title's item (begin) once the title is known to be ours, before it writes
// or logs anything.
func (s *Syncer) match(ctx context.Context, rec *Record, dryRun bool, begin func() context.Context) (*Match, error) {
	if s.matchOnly() {
		return s.Matcher.MatchExistingIn(ctx, rec, dryRun, begin)
	}
	return s.Matcher.Match(ctx, rec, dryRun)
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
