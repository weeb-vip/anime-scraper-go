package anilist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// errDone ends a walk early without an error: the limit was reached, or an
// updated-since walk met an older title.
var errDone = errors.New("anilist: walk done")

// Problems is what a discovery left out without stopping: titles AniList
// returned that could not be mapped, and the windows or batches whose
// remaining pages were skipped because a query failed (after the client's
// retries). Rerunning the same sync picks them up again.
type Problems struct {
	Unmapped []int
	Skipped  []string
	// Capped is the queries that reached AniList's result cap with titles
	// left over that no smaller query could reach.
	Capped []string
}

func (p Problems) Empty() bool {
	return len(p.Unmapped) == 0 && len(p.Skipped) == 0 && len(p.Capped) == 0
}

func (p Problems) String() string {
	var parts []string
	if len(p.Unmapped) > 0 {
		parts = append(parts, fmt.Sprintf("%d titles could not be mapped (AniList ids %v)", len(p.Unmapped), p.Unmapped))
	}
	if len(p.Skipped) > 0 {
		parts = append(parts, fmt.Sprintf("%d windows or batches skipped: %s", len(p.Skipped), strings.Join(p.Skipped, "; ")))
	}
	if len(p.Capped) > 0 {
		parts = append(parts, fmt.Sprintf("%d queries cut short by the %d-result cap: %s", len(p.Capped), MaxResults, strings.Join(p.Capped, "; ")))
	}
	return strings.Join(parts, "; ")
}

// Problems is what the last DiscoverRecords left out.
func (s *Source) Problems() Problems { return s.problems }

// pageError is a page of a walk that could not be fetched or read.
type pageError struct {
	page int
	err  error
}

func (e *pageError) Error() string { return e.err.Error() }
func (e *pageError) Unwrap() error { return e.err }

// skipped records err as a skipped window or batch and returns nil, when
// err is a failed page; anything else (a refusal that stops the run, the
// context ending, the sync's own errors) is returned to stop the walk.
func (s *Source) skipped(ctx context.Context, what string, err error) error {
	var pe *pageError
	if !errors.As(err, &pe) || errors.Is(err, catalog.ErrStopRun) || ctx.Err() != nil {
		return err
	}
	msg := fmt.Sprintf("%s from page %d (%s)", what, pe.page, pe.err)
	s.Client.Log.Warn(ctx, "Skipped AniList %s", msg)
	s.problems.Skipped = append(s.problems.Skipped, msg)
	return nil
}

// capped Warns that what reached the result cap with titles left over that
// were not synced, and records it in Problems.
// hint, if any, is appended to the Warn.
func (s *Source) capped(ctx context.Context, what, hint string) {
	s.Client.Log.Warn(ctx, "AniList has more than %d %s, its result cap: the rest were not synced%s", s.maxResults(), what, hint)
	s.problems.Capped = append(s.problems.Capped, what)
}

// emitter hands a walk's Media to the sync, once each.
type emitter struct {
	ctx   context.Context
	src   *Source
	fn    func(catalog.Fetched) error
	limit int
	seen  int
	// since, when set, ends the walk at the first title updated before it
	// (the updated-since walk is newest first).
	since *time.Time
	// done, when set, skips titles already handed over: the full walk's
	// windows can overlap when one is walked again in parts.
	done map[int]bool
	// expect is this discovery's expected-title count.
	expect *expectation
}

// emit hands over one Media; at is where it was ("page 3, title 7").
func (e *emitter) emit(raw json.RawMessage, at string) error {
	var head struct {
		ID        int   `json:"id"`
		UpdatedAt int64 `json:"updatedAt"`
	}
	if err := json.Unmarshal(raw, &head); err != nil || head.ID == 0 {
		if err == nil {
			err = errors.New("no id")
		}
		msg := fmt.Sprintf("an unreadable AniList title at %s (%s)", at, err)
		e.src.Client.Log.Warn(e.ctx, "Skipped %s", msg)
		e.src.problems.Skipped = append(e.src.problems.Skipped, msg)
		return nil
	}
	if e.since != nil && head.UpdatedAt < e.since.Unix() {
		return errDone
	}
	if e.done != nil {
		if e.done[head.ID] {
			return nil
		}
		e.done[head.ID] = true
	}
	f, err := fetched(raw)
	if err != nil {
		e.src.Client.Log.Warn(e.ctx, "Could not map AniList title %d: %s", head.ID, err)
		e.src.problems.Unmapped = append(e.src.problems.Unmapped, head.ID)
		return nil
	}
	if err := e.fn(f); err != nil {
		return err
	}
	e.seen++
	if e.limit > 0 && e.seen >= e.limit {
		return errDone
	}
	return nil
}

func (s *Source) maxResults() int {
	if s.MaxResults <= 0 || s.MaxResults > MaxResults {
		return MaxResults
	}
	return s.MaxResults
}

func (s *Source) now() time.Time {
	if s.Now == nil {
		return time.Now()
	}
	return s.Now()
}

// walk pages through query from page 1, handing each Media to emit, until
// AniList says there is no next page. total, when set, hears the query's
// pageInfo.total from its first page (at most the result cap). It never asks past the result cap:
// capped reports that it stopped there with more titles to come (a next
// page, or a full last page, whatever hasNextPage says), which is never the
// end of the query. A page that fails is a *pageError.
func (s *Source) walk(ctx context.Context, query string, vars map[string]any, emit func(raw json.RawMessage, at string) error, total func(n int)) (capped bool, err error) {
	per := s.perPage()
	lastPage := max(s.maxResults()/per, 1)
	for pageNo := 1; ; pageNo++ {
		v := maps.Clone(vars)
		v["page"], v["perPage"] = pageNo, per
		data, err := s.Client.Query(ctx, query, v)
		if err != nil {
			return false, &pageError{page: pageNo, err: err}
		}
		var p page
		if err := json.Unmarshal(data, &p); err != nil {
			return false, &pageError{page: pageNo, err: fmt.Errorf("anilist: decoding page: %w", err)}
		}
		if pageNo == 1 && total != nil && p.Page.PageInfo.Total != nil {
			total(min(*p.Page.PageInfo.Total, s.maxResults()))
		}
		for i, raw := range p.Page.Media {
			if err := emit(raw, fmt.Sprintf("page %d, title %d", pageNo, i+1)); err != nil {
				return false, err
			}
		}
		if pageNo >= lastPage && (p.Page.PageInfo.HasNextPage || len(p.Page.Media) >= per) {
			return true, nil
		}
		if !p.Page.PageInfo.HasNextPage || len(p.Page.Media) == 0 {
			return false, nil
		}
	}
}

// walkAll walks every title of kind, which no single query can (MaxResults):
// first those with no start date (one query; under 4,950 of each kind on
// 2026-12-13), then by start date, a year at a time from 1940 (one window
// before it, one after the next few years), each in id order. A window that
// reaches the cap is walked again as smaller windows (a year as its months,
// a month as its days); only a single date past the cap is left short, with
// a Warn. Titles already handed over are skipped, so a split window's first
// 5,000 are not synced twice. A failed page skips the rest of its window
// (see Problems), not the walk. When the run listens for its expected size
// (DiscoverQuery.Expect), the windows are counted and split first
// (count.go) and the walk takes the counted windows instead.
func (s *Source) walkAll(ctx context.Context, kind taxonomy.MediaKind, em *emitter) error {
	em.done = map[int]bool{}
	before := len(s.problems.Skipped) + len(s.problems.Capped)
	pl, err := s.counted(ctx, kind, startWindows(s.now().Year()), true, em)
	if err != nil {
		return err
	}
	// Uncounted, every window's total is a floor until the last one has
	// given its own.
	em.expect.pending = 1 + len(pl.windows)
	em.expect.reached(0)
	var total *int
	from := em.seen
	capped, err := s.walk(ctx, queryNoStartDate, map[string]any{"type": MediaType(kind)}, em.emit, func(n int) { total = &n })
	got := em.seen - from
	if err == nil && total != nil {
		got = *total
	}
	em.expect.counted(got)
	em.expect.adjust(got - pl.undated)
	if err != nil {
		// A failed page here skips only these titles, not the dated windows.
		if err := s.skipped(ctx, fmt.Sprintf("%s titles with no start date", kind), err); err != nil {
			return err
		}
	}
	if capped {
		s.capped(ctx, fmt.Sprintf("%s titles with no start date", kind), "")
	}
	if err := s.walkPlan(ctx, kind, pl, em); err != nil {
		return err
	}
	if left := len(s.problems.Skipped) + len(s.problems.Capped) - before; left > 0 {
		s.Client.Log.Info(ctx, "Walked AniList's %s: %d titles, with %d windows skipped or cut short (listed at the end)", kind, len(em.done), left)
	} else {
		s.Client.Log.Info(ctx, "Walked every AniList %s: %d titles", kind, len(em.done))
	}
	return nil
}

// walkPlan walks the plan's windows, correcting a counted plan's count by
// what each window turned out to hold, and closes the count once all are
// walked.
func (s *Source) walkPlan(ctx context.Context, kind taxonomy.MediaKind, pl *plan, em *emitter) error {
	for i, w := range pl.windows {
		em.expect.reached(0)
		got, err := s.walkWindow(ctx, kind, w, em)
		if err != nil {
			return err
		}
		if pl.counted {
			em.expect.adjust(got - pl.totals[i])
		}
	}
	em.expect.close()
	return nil
}

// walkYear walks the titles of kind whose start date falls in year: one
// window of the full walk, split the same way if it reaches the cap. A
// title whose start year AniList does not know is in no year.
func (s *Source) walkYear(ctx context.Context, kind taxonomy.MediaKind, year int, em *emitter) error {
	em.done = map[int]bool{}
	before := len(s.problems.Skipped) + len(s.problems.Capped)
	w := window{year * 10000, (year + 1) * 10000}
	pl, err := s.counted(ctx, kind, []window{w}, false, em)
	if err != nil {
		return err
	}
	if err := s.walkPlan(ctx, kind, pl, em); err != nil {
		return err
	}
	if left := len(s.problems.Skipped) + len(s.problems.Capped) - before; left > 0 {
		s.Client.Log.Info(ctx, "Walked AniList's %s starting %s: %d titles, with %d windows skipped or cut short (listed at the end)", kind, w, len(em.done), left)
	} else {
		s.Client.Log.Info(ctx, "Walked every AniList %s starting %s: %d titles", kind, w, len(em.done))
	}
	return nil
}

// walkWindow walks one start-date window, splitting it at the cap. got is
// how many titles it comes to: its total, or for a split window its parts'
// (at least its capped total), or, when a page failed part way, the titles
// it handed over.
func (s *Source) walkWindow(ctx context.Context, kind taxonomy.MediaKind, w window, em *emitter) (got int, err error) {
	vars := map[string]any{"type": MediaType(kind)}
	greater, lesser := w.lo > 0, w.hi < maxFuzzyDate
	if greater {
		vars["greater"] = w.lo - 1
	}
	if lesser {
		vars["lesser"] = w.hi
	}
	var total *int
	from := em.seen
	capped, err := s.walk(ctx, queryStartDates(greater, lesser), vars, em.emit, func(n int) { total = &n })
	handed := em.seen - from
	parts := w.split()
	if err != nil {
		// Only what was handed over counts: the rest is skipped.
		em.expect.counted(handed)
		return handed, s.skipped(ctx, fmt.Sprintf("%s titles starting %s", kind, w), err)
	}
	got = handed
	if total != nil {
		got = max(*total, handed)
	}
	if !capped {
		em.expect.counted(got)
		return got, nil
	}
	if len(parts) == 0 {
		em.expect.counted(got)
		s.capped(ctx, fmt.Sprintf("%s titles starting %s", kind, w), " (a single date: it cannot be split further)")
		return got, nil
	}
	s.Client.Log.Info(ctx, "AniList's %s titles starting %s reach its %d-result cap: walking them as %d smaller windows",
		kind, w, s.maxResults(), len(parts))
	em.expect.splitting(got)
	defer em.expect.joined()
	sum := 0
	for _, p := range parts {
		n, err := s.walkWindow(ctx, kind, p, em)
		if err != nil {
			return max(sum, got), err
		}
		sum += n
	}
	return max(sum, got), nil
}

// walkMalIDs fetches the titles AniList cross-references to malIDs, PerPage
// ids a request, and reports how many ids AniList has no title for.
func (s *Source) walkMalIDs(ctx context.Context, kind taxonomy.MediaKind, malIDs []int, em *emitter) error {
	found := map[int]bool{}
	note := func(raw json.RawMessage, at string) error {
		var head struct {
			IDMal *int `json:"idMal"`
		}
		_ = json.Unmarshal(raw, &head)
		if head.IDMal != nil {
			found[*head.IDMal] = true
		}
		return em.emit(raw, at)
	}
	// Each id is expected to be one title until its batch gives its total.
	em.expect.pending = (len(malIDs) + PerPage - 1) / PerPage
	em.expect.guess = len(malIDs)
	if em.expect.on() {
		em.expect.send()
	}
	for start := 0; start < len(malIDs); start += PerPage {
		batch := malIDs[start:min(start+PerPage, len(malIDs))]
		em.expect.reached(len(batch))
		var total *int
		from := em.seen
		capped, err := s.walk(ctx, queryByMalIDs, map[string]any{"type": MediaType(kind), "malIDs": batch}, note, func(n int) { total = &n })
		if err != nil {
			// The batch's ids are no longer expected: only what it handed
			// over counts.
			em.expect.counted(em.seen - from)
			if err := s.skipped(ctx, fmt.Sprintf("%s for MAL ids %d-%d", kind, batch[0], batch[len(batch)-1]), err); err != nil {
				return err
			}
			// Not reported as missing: they were never asked about.
			for _, id := range batch {
				found[id] = true
			}
			continue
		}
		got := em.seen - from
		if total != nil {
			got = max(*total, got)
		}
		em.expect.counted(got)
		if capped {
			s.capped(ctx, fmt.Sprintf("%s titles for MAL ids %d-%d", kind, batch[0], batch[len(batch)-1]), "")
		}
	}
	em.expect.close()
	var missing []int
	for _, id := range malIDs {
		if !found[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		s.Client.Log.Info(ctx, "%d of %d MAL %s ids have no AniList title", len(missing), len(malIDs), kind)
		shown := missing[:min(len(missing), 200)]
		s.Client.Log.Debug(ctx, "MAL %s ids with no AniList title (first %d): %v", kind, len(shown), shown)
	}
	return nil
}

// window is the fuzzy start dates lo <= d < hi. AniList's FuzzyDateInt is
// YYYYMMDD with 00 for an unknown month or day, so 20270000 (2027, month
// unknown) sorts before 20270101 and falls in 2027's window. Its filters
// are strict (startDate_greater: 20090405 leaves out a title that started
// 2009-04-05; checked 2026-12-13), hence greater = lo-1, lesser = hi. A
// window from 0 has no lower filter and one to maxFuzzyDate no upper one.
type window struct{ lo, hi int }

// maxFuzzyDate is one past 9999-99-99.
const maxFuzzyDate = 100000000

// firstYear is the full walk's first one-year window; everything earlier is
// one window, split in halves if it ever reaches the cap.
const firstYear = 1940

// startWindows is the full walk: before firstYear, each year to a few past
// year (announced titles), then everything later.
func startWindows(year int) []window {
	last := year + 3
	ws := []window{{0, firstYear * 10000}}
	for y := firstYear; y <= last; y++ {
		ws = append(ws, window{y * 10000, (y + 1) * 10000})
	}
	return append(ws, window{(last + 1) * 10000, maxFuzzyDate})
}

// split is the smaller windows that cover w: a year becomes its "month
// unknown" dates and its months, a month its "day unknown" dates and its
// days, several years two halves on a year boundary, anything else two
// halves. A single date cannot be split (nil).
func (w window) split() []window {
	span := w.hi - w.lo
	var unit, n int
	switch {
	case span <= 1:
		return nil
	case w.lo%10000 == 0 && span == 10000:
		unit, n = 100, 13 // month 00 (unknown), then 01-12
	case w.lo%100 == 0 && span == 100:
		unit, n = 1, 32 // day 00 (unknown), then 01-31
	case w.lo%10000 == 0 && w.hi%10000 == 0:
		mid := w.lo + span/10000/2*10000
		return []window{{w.lo, mid}, {mid, w.hi}}
	default:
		mid := w.lo + span/2
		return []window{{w.lo, mid}, {mid, w.hi}}
	}
	out := make([]window, 0, n)
	for i := range n {
		out = append(out, window{w.lo + i*unit, w.lo + (i+1)*unit})
	}
	// The last part runs to the end, so impossible dates (month 13, day 32)
	// are still covered.
	out[n-1].hi = w.hi
	return out
}

func (w window) String() string {
	span := w.hi - w.lo
	switch {
	case w.lo%10000 == 0 && span == 10000:
		return fmt.Sprintf("in %04d", w.lo/10000)
	case w.lo%100 == 0 && span == 100:
		return fmt.Sprintf("in %04d-%02d", w.lo/10000, w.lo/100%100)
	case span == 1:
		return "on " + dateString(w.lo)
	}
	return fmt.Sprintf("from %s to before %s", dateString(w.lo), dateString(w.hi))
}

func dateString(d int) string {
	return fmt.Sprintf("%04d-%02d-%02d", d/10000, d/100%100, d%100)
}
