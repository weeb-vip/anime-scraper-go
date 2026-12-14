package anilist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// PerPage is AniList's page size maximum.
const PerPage = 50

// MaxResults is the deepest AniList pages one query: page 100 at PerPage 50.
// A deeper page is refused with HTTP 400 "Page depth exceeds maximum allowed
// for API requests (5000 entries)" (testdata/page_depth_error.json, recorded
// 2026-12-13), so a query with more titles than this can never be walked to
// its end; pageInfo.total is no help either (it reads 5000 for any big set).
const MaxResults = 5000

// Source is AniList as a catalog.Source. It also implements
// catalog.BatchFetcher (50 ids per request), catalog.RecordDiscoverer
// (discovery pages carry the full Media) and catalog.PayloadFetcher.
type Source struct {
	Client  *Client
	PerPage int
	// MaxResults is AniList's result cap (the MaxResults constant; tests
	// lower it).
	MaxResults int
	// Now is the clock the full walk's last year comes from.
	Now func() time.Time

	problems Problems
	// expect is the running discovery's expected-title count.
	expect *expectation
}

func NewSource(c *Client) *Source {
	return &Source{Client: c, PerPage: PerPage, MaxResults: MaxResults, Now: time.Now}
}

var (
	_ catalog.Source           = (*Source)(nil)
	_ catalog.BatchFetcher     = (*Source)(nil)
	_ catalog.RecordDiscoverer = (*Source)(nil)
	_ catalog.PayloadFetcher   = (*Source)(nil)
)

func (s *Source) Name() string { return taxonomy.SourceAniList }

func (s *Source) Kinds() []taxonomy.MediaKind {
	return []taxonomy.MediaKind{taxonomy.MediaAnime, taxonomy.MediaWork}
}

func (s *Source) Limits() catalog.RateLimit {
	return catalog.RateLimit{PerMinute: s.Client.PerMinute(), Burst: 1}
}

func (s *Source) perPage() int {
	if s.PerPage <= 0 || s.PerPage > PerPage {
		return PerPage
	}
	return s.PerPage
}

func (s *Source) Fetch(ctx context.Context, ref catalog.Ref) (*catalog.Record, error) {
	f, err := s.FetchPayload(ctx, ref)
	if err != nil {
		return nil, err
	}
	return f.Record, nil
}

func (s *Source) FetchPayload(ctx context.Context, ref catalog.Ref) (catalog.Fetched, error) {
	id, err := strconv.Atoi(ref.SourceID)
	if err != nil {
		return catalog.Fetched{}, fmt.Errorf("anilist: bad id %q", ref.SourceID)
	}
	data, err := s.Client.Query(ctx, queryMedia, map[string]any{"id": id, "type": MediaType(ref.Kind)})
	if err != nil {
		return catalog.Fetched{}, err
	}
	var out struct {
		Media json.RawMessage `json:"Media"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return catalog.Fetched{}, err
	}
	if len(out.Media) == 0 || string(out.Media) == "null" {
		return catalog.Fetched{}, ErrNotFound
	}
	return fetched(out.Media)
}

func fetched(raw json.RawMessage) (catalog.Fetched, error) {
	rec, err := MapMedia(raw)
	if err != nil {
		return catalog.Fetched{}, err
	}
	return catalog.Fetched{Record: rec, Payload: raw}, nil
}

type page struct {
	Page struct {
		PageInfo struct {
			HasNextPage bool `json:"hasNextPage"`
			// Total is how many titles the query has, read as at most
			// MaxResults: AniList reads 5000 for any bigger set. Nil when
			// the answer leaves it out.
			Total *int `json:"total"`
		} `json:"pageInfo"`
		Media []json.RawMessage `json:"media"`
	} `json:"Page"`
}

func (s *Source) FetchBatch(ctx context.Context, kind taxonomy.MediaKind, ids []string) ([]catalog.Fetched, error) {
	var out []catalog.Fetched
	for start := 0; start < len(ids); start += PerPage {
		end := min(start+PerPage, len(ids))
		nums := make([]int, 0, end-start)
		for _, id := range ids[start:end] {
			n, err := strconv.Atoi(strings.TrimSpace(id))
			if err != nil {
				return out, fmt.Errorf("anilist: bad id %q", id)
			}
			nums = append(nums, n)
		}
		data, err := s.Client.Query(ctx, queryByIDs, map[string]any{"ids": nums, "type": MediaType(kind), "perPage": PerPage})
		if err != nil {
			return out, err
		}
		var p page
		if err := json.Unmarshal(data, &p); err != nil {
			return out, err
		}
		for _, raw := range p.Page.Media {
			f, err := fetched(raw)
			if err != nil {
				return out, err
			}
			out = append(out, f)
		}
	}
	return out, nil
}

// Discover lists the refs DiscoverRecords would walk.
func (s *Source) Discover(ctx context.Context, q catalog.DiscoverQuery) ([]catalog.Ref, error) {
	var refs []catalog.Ref
	err := s.DiscoverRecords(ctx, q, func(f catalog.Fetched) error {
		refs = append(refs, f.Record.Ref)
		return nil
	})
	return refs, err
}

// DiscoverRecords walks what q asks for, a page of PerPage at a time:
//   - q.Season ("WINTER_2027"): that season's anime;
//   - q.UpdatedSince: the titles AniList changed since then, newest first,
//     stopping at the first older one;
//   - q.All: every title, by start date (see walkAll);
//   - q.Year: the titles that started that year (see walkYear);
//   - q.MalIDs: the titles AniList cross-references to those MAL ids.
//
// AniList answers no query past MaxResults titles (page 100 of 50): a season
// or updated-since walk that reaches it logs a Warn, since the rest are not
// synced; the full walk splits the window instead.
func (s *Source) DiscoverRecords(ctx context.Context, q catalog.DiscoverQuery, fn func(catalog.Fetched) error) error {
	vars := map[string]any{"type": MediaType(q.Kind)}
	s.problems = Problems{}
	s.expect = &expectation{report: q.Expect}
	em := &emitter{ctx: ctx, src: s, fn: fn, limit: q.Limit}
	var err error
	switch {
	case q.All:
		err = s.walkAll(ctx, q.Kind, em)
	case q.Year != 0:
		err = s.walkYear(ctx, q.Kind, q.Year, em)
	case len(q.MalIDs) > 0:
		err = s.walkMalIDs(ctx, q.Kind, q.MalIDs, em)
	case q.Season != "":
		season, year, perr := ParseSeason(q.Season)
		if perr != nil {
			return perr
		}
		if q.Kind == taxonomy.MediaWork {
			return errors.New("anilist: seasons are for anime only")
		}
		vars["season"], vars["seasonYear"] = season, year
		var capped bool
		// One query: past the cap the rest are not synced, so its total
		// (read as at most the cap) is the whole run.
		capped, err = s.walk(ctx, querySeason, vars, em.emit, s.expect.counted)
		if capped {
			s.capped(ctx, fmt.Sprintf("%s titles in %s", q.Kind, q.Season), "")
		}
	case q.UpdatedSince != nil:
		em.since = q.UpdatedSince
		var capped bool
		// No expected count: the query is every title, newest change first,
		// and the walk stops at the first one older than since.
		capped, err = s.walk(ctx, queryUpdated, vars, em.emit, nil)
		if capped {
			s.capped(ctx, fmt.Sprintf("%s titles changed since %s", q.Kind, q.UpdatedSince.UTC().Format(time.RFC3339)),
				" (sync anilist --all walks everything)")
		}
	default:
		return errors.New("anilist: discovery needs a season, a year, an updated-since time, MAL ids or all")
	}
	if errors.Is(err, errDone) {
		return nil
	}
	return err
}

// ParseSeason splits "WINTER_2027" into AniList's MediaSeason and year.
func ParseSeason(s string) (string, int, error) {
	parts := strings.Split(strings.ToUpper(strings.TrimSpace(s)), "_")
	if len(parts) != 2 {
		return "", 0, fmt.Errorf("season %q: want SEASON_YEAR, e.g. WINTER_2027", s)
	}
	switch parts[0] {
	case "WINTER", "SPRING", "SUMMER", "FALL":
	default:
		return "", 0, fmt.Errorf("season %q: %s is not WINTER, SPRING, SUMMER or FALL", s, parts[0])
	}
	year, err := strconv.Atoi(parts[1])
	if err != nil || year < 1900 {
		return "", 0, fmt.Errorf("season %q: bad year", s)
	}
	return parts[0], year, nil
}
