package anilist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// queryCountStartDates and queryCountNoStartDate ask only for a query's
// pageInfo.total (one id on one page): the full walk's windows, counted
// before the walk so the run knows its size from the start.
func queryCountStartDates(greater, lesser bool) string {
	params, filters := "", ""
	if greater {
		params += ", $greater: FuzzyDateInt"
		filters += ", startDate_greater: $greater"
	}
	if lesser {
		params += ", $lesser: FuzzyDateInt"
		filters += ", startDate_lesser: $lesser"
	}
	return `query ($type: MediaType` + params + `, $page: Int, $perPage: Int) {
  Page(page: $page, perPage: $perPage) {
    pageInfo { total }
    media(type: $type` + filters + `, sort: ID) { id }
  }
}`
}

const queryCountNoStartDate = `query ($type: MediaType, $page: Int, $perPage: Int) {
  Page(page: $page, perPage: $perPage) {
    pageInfo { total }
    media(type: $type, startDate: null, sort: ID) { id }
  }
}`

// plan is the windows a full or year walk walks. A counted plan's windows
// are each under the result cap (unless a single date that cannot be
// split), with the totals they were counted at.
type plan struct {
	windows []window
	totals  []int
	undated int
	counted bool
}

// total asks AniList for one query's total, read as at most the cap.
func (s *Source) total(ctx context.Context, query string, vars map[string]any) (int, error) {
	vars["page"], vars["perPage"] = 1, 1
	data, err := s.Client.Query(ctx, query, vars)
	if err != nil {
		return 0, err
	}
	var p page
	if err := json.Unmarshal(data, &p); err != nil {
		return 0, fmt.Errorf("anilist: decoding a count: %w", err)
	}
	if p.Page.PageInfo.Total == nil {
		return 0, errors.New("anilist: a count without pageInfo.total")
	}
	return min(*p.Page.PageInfo.Total, s.maxResults()), nil
}

// count asks for the total of every window before the walk (and of the
// titles with no start date, when undated), one request each, splitting a
// window at the cap exactly as the walk would and counting its parts
// instead. The walk then walks the windows counted, so no window is asked
// about twice. The expectation hears each total (a floor while windows are
// left) and, once all are in, the full count with more = false.
func (s *Source) count(ctx context.Context, kind taxonomy.MediaKind, ws []window, undated bool, em *emitter) (*plan, error) {
	n := len(ws)
	if undated {
		n++
	}
	s.Client.Log.Info(ctx, "Counting AniList titles: %d windows", n)
	em.expect.pending = n
	pl := &plan{counted: true}
	if undated {
		em.expect.reached(0)
		t, err := s.total(ctx, queryCountNoStartDate, map[string]any{"type": MediaType(kind)})
		if err != nil {
			return nil, err
		}
		pl.undated = t
		em.expect.counted(t)
	}
	for _, w := range ws {
		em.expect.reached(0)
		if err := s.countWindow(ctx, kind, w, pl, em); err != nil {
			return nil, err
		}
	}
	total, _ := em.expect.count()
	s.Client.Log.Info(ctx, "Counted %d AniList %s titles in %d windows", total, kind, len(pl.windows))
	return pl, nil
}

func (s *Source) countWindow(ctx context.Context, kind taxonomy.MediaKind, w window, pl *plan, em *emitter) error {
	vars := map[string]any{"type": MediaType(kind)}
	greater, lesser := w.lo > 0, w.hi < maxFuzzyDate
	if greater {
		vars["greater"] = w.lo - 1
	}
	if lesser {
		vars["lesser"] = w.hi
	}
	t, err := s.total(ctx, queryCountStartDates(greater, lesser), vars)
	if err != nil {
		return fmt.Errorf("counting %s titles starting %s: %w", kind, w, err)
	}
	parts := w.split()
	if t < s.maxResults() || len(parts) == 0 {
		// A single date past the cap is walked as it is; the walk Warns.
		em.expect.counted(t)
		pl.windows = append(pl.windows, w)
		pl.totals = append(pl.totals, t)
		return nil
	}
	s.Client.Log.Info(ctx, "AniList's %s titles starting %s reach its %d-result cap: counting them as %d smaller windows",
		kind, w, s.maxResults(), len(parts))
	em.expect.splitting(t)
	defer em.expect.joined()
	for _, p := range parts {
		if err := s.countWindow(ctx, kind, p, pl, em); err != nil {
			return err
		}
	}
	return nil
}

// counted is the plan for walking ws: counted up front when the run listens
// for its expected size and has no small --limit (under the cap the walk
// would stop long before the count paid for itself), else ws as they are,
// counted as the walk goes. A count that fails is logged and the walk
// counts as it goes instead; only the run ending stops it.
func (s *Source) counted(ctx context.Context, kind taxonomy.MediaKind, ws []window, undated bool, em *emitter) (*plan, error) {
	walk := &plan{windows: ws}
	if !em.expect.on() || (em.limit > 0 && em.limit < s.maxResults()) {
		return walk, nil
	}
	pl, err := s.count(ctx, kind, ws, undated, em)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		s.Client.Log.Info(ctx, "Could not count AniList's %s titles up front (%s): counting them as the walk goes", kind, err)
		em.expect.restart()
		return walk, nil
	}
	// The count is final: the walk only corrects it (walkPlan).
	em.expect.fix()
	return pl, nil
}
