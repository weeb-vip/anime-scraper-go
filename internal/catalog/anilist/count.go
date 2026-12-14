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

// plan is a counted walk: the windows to walk, each under the result cap
// unless it is a single date that cannot be split.
type plan struct{ windows []window }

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
func (s *Source) count(ctx context.Context, kind taxonomy.MediaKind, ws []window, undated bool) (*plan, error) {
	n := len(ws)
	if undated {
		n++
	}
	s.Client.Log.Info(ctx, "Counting AniList titles: %d windows", n)
	s.expect.pending = n
	if undated {
		s.expect.reached(0)
		t, err := s.total(ctx, queryCountNoStartDate, map[string]any{"type": MediaType(kind)})
		if err != nil {
			return nil, err
		}
		s.expect.counted(t)
	}
	pl := &plan{}
	for _, w := range ws {
		s.expect.reached(0)
		if err := s.countWindow(ctx, kind, w, pl); err != nil {
			return nil, err
		}
	}
	total, _ := s.expect.count()
	s.Client.Log.Info(ctx, "Counted %d AniList %s titles in %d windows", total, kind, len(pl.windows))
	return pl, nil
}

func (s *Source) countWindow(ctx context.Context, kind taxonomy.MediaKind, w window, pl *plan) error {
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
		s.expect.counted(t)
		pl.windows = append(pl.windows, w)
		return nil
	}
	s.Client.Log.Info(ctx, "AniList's %s titles starting %s reach its %d-result cap: counting them as %d smaller windows",
		kind, w, s.maxResults(), len(parts))
	s.expect.splitting(t)
	defer s.expect.joined()
	for _, p := range parts {
		if err := s.countWindow(ctx, kind, p, pl); err != nil {
			return err
		}
	}
	return nil
}

// counted runs count when the run listens for its expected size, and says
// whether the walk should follow its plan. A count that fails is logged and
// the walk counts as it goes instead (a floor until the last window); only
// the run ending stops it.
func (s *Source) counted(ctx context.Context, kind taxonomy.MediaKind, ws []window, undated bool) (*plan, error) {
	if !s.expect.on() {
		return nil, nil
	}
	pl, err := s.count(ctx, kind, ws, undated)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		s.Client.Log.Info(ctx, "Could not count AniList's %s titles up front (%s): counting them as the walk goes", kind, err)
		s.expect.restart()
		return nil, nil
	}
	// The count is final: the walk's own totals change nothing.
	s.expect.fixed = true
	return pl, nil
}
