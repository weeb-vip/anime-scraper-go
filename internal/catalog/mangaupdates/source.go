package mangaupdates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/httpapi"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// ErrNotFound is MangaUpdates answering 404 (no series with that id, or a
// retired id).
var ErrNotFound = httpapi.ErrNotFound

// KnownIDs lists the series ids to sync when none are given: the series the
// crosswalk tied to our works (external_id rows of source mangaupdates),
// stalest first, at most limit (0: all).
type KnownIDs func(ctx context.Context, limit int) ([]string, error)

// Source is MangaUpdates as a catalog.Source. It fetches one series per
// request (the API has no batch read) and is match-only.
type Source struct {
	Client *httpapi.Client
	Known  KnownIDs
}

func NewSource(c *httpapi.Client, known KnownIDs) *Source {
	return &Source{Client: c, Known: known}
}

var (
	_ catalog.Source         = (*Source)(nil)
	_ catalog.PayloadFetcher = (*Source)(nil)
	_ catalog.MatchOnly      = (*Source)(nil)
)

func (s *Source) Name() string { return taxonomy.SourceMangaUpdate }

func (s *Source) Kinds() []taxonomy.MediaKind { return []taxonomy.MediaKind{taxonomy.MediaWork} }

func (s *Source) Limits() catalog.RateLimit {
	return catalog.RateLimit{PerMinute: s.Client.PerMinute(), Burst: 1}
}

// MatchOnly: a series updates a work the crosswalk found, never creates one.
func (s *Source) MatchOnly() bool { return true }

func (s *Source) Fetch(ctx context.Context, ref catalog.Ref) (*catalog.Record, error) {
	f, err := s.FetchPayload(ctx, ref)
	if err != nil {
		return nil, err
	}
	return f.Record, nil
}

func (s *Source) FetchPayload(ctx context.Context, ref catalog.Ref) (catalog.Fetched, error) {
	if ref.Kind != taxonomy.MediaWork {
		return catalog.Fetched{}, fmt.Errorf("mangaupdates: only works, not %s", ref.Kind)
	}
	// ref.SourceID is already the canonical decimal id (external_id rows,
	// and --ids once ParseID read them). It is not parsed again: ParseID
	// reads raw input, where a short number is a legacy id and seven digits
	// a base36 slug, and a canonical id can have that many digits.
	id := ref.SourceID
	if n, err := strconv.ParseInt(id, 10, 64); err != nil || n <= 0 || strconv.FormatInt(n, 10) != id {
		return catalog.Fetched{}, fmt.Errorf("mangaupdates: %q is not a decimal series id", id)
	}
	raw, err := s.Client.Get(ctx, "/series/"+id, nil)
	var nf *httpapi.NotFoundError
	if errors.As(err, &nf) && seriesNotFound(nf.Body) {
		return catalog.Fetched{}, fmt.Errorf("mangaupdates: series %s: %w (%w)", id, catalog.ErrGone, err)
	}
	if err != nil {
		return catalog.Fetched{}, err
	}
	rec, err := MapSeries(raw)
	if err != nil {
		return catalog.Fetched{}, err
	}
	if rec.Ref.SourceID != id {
		return catalog.Fetched{}, fmt.Errorf("mangaupdates: asked for series %s, got %s", id, rec.Ref.SourceID)
	}
	payload, err := Payload(raw)
	if err != nil {
		return catalog.Fetched{}, err
	}
	return catalog.Fetched{Record: rec, Payload: payload}, nil
}

// Discover lists the crosswalked series (q.Limit caps them). MangaUpdates
// has no "changed since" listing for series, so q.UpdatedSince is refused.
func (s *Source) Discover(ctx context.Context, q catalog.DiscoverQuery) ([]catalog.Ref, error) {
	if q.Kind != taxonomy.MediaWork {
		return nil, fmt.Errorf("mangaupdates: only works, not %s", q.Kind)
	}
	if q.Season != "" || q.UpdatedSince != nil {
		return nil, errors.New("mangaupdates: discovery is the crosswalked series only (no seasons, no updated-since)")
	}
	if s.Known == nil {
		return nil, errors.New("mangaupdates: no crosswalk lister configured")
	}
	ids, err := s.Known(ctx, q.Limit)
	if err != nil {
		return nil, err
	}
	refs := make([]catalog.Ref, 0, len(ids))
	for _, id := range ids {
		if _, err := strconv.ParseInt(id, 10, 64); err != nil {
			continue
		}
		refs = append(refs, catalog.Ref{Kind: taxonomy.MediaWork, Source: taxonomy.SourceMangaUpdate, SourceID: id})
	}
	return refs, nil
}

// seriesNotFound says a 404's body is MangaUpdates' own answer for a series
// it does not have: its API error shape, {"status": "exception", "reason":
// "..."}, with a reason about the series. Any other 404 (an HTML page, an
// empty body, a route that moved) is not taken as the series being gone,
// so it never retires a crosswalk row.
func seriesNotFound(body []byte) bool {
	var e struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	if json.Unmarshal(body, &e) != nil || e.Status != "exception" {
		return false
	}
	r := strings.ToLower(e.Reason)
	return strings.Contains(r, "series") && (strings.Contains(r, "not found") || strings.Contains(r, "not exist") || strings.Contains(r, "does not exist") || strings.Contains(r, "no series"))
}
