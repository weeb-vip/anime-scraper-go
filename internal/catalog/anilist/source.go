package anilist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// PerPage is AniList's page size maximum.
const PerPage = 50

// Source is AniList as a catalog.Source. It also implements
// catalog.BatchFetcher (50 ids per request), catalog.RecordDiscoverer
// (discovery pages carry the full Media) and catalog.PayloadFetcher.
type Source struct {
	Client  *Client
	PerPage int
}

func NewSource(c *Client) *Source { return &Source{Client: c, PerPage: PerPage} }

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

// DiscoverRecords walks a season (q.Season, "WINTER_2027") or the titles
// AniList changed since q.UpdatedSince (newest first, stopping at the first
// older one), a page of PerPage at a time.
func (s *Source) DiscoverRecords(ctx context.Context, q catalog.DiscoverQuery, fn func(catalog.Fetched) error) error {
	vars := map[string]any{"type": MediaType(q.Kind), "perPage": s.perPage()}
	var query string
	switch {
	case q.Season != "":
		season, year, err := ParseSeason(q.Season)
		if err != nil {
			return err
		}
		if q.Kind == taxonomy.MediaWork {
			return errors.New("anilist: seasons are for anime only")
		}
		query = querySeason
		vars["season"], vars["seasonYear"] = season, year
	case q.UpdatedSince != nil:
		query = queryUpdated
	default:
		return errors.New("anilist: discovery needs a season or an updated-since time")
	}

	seen := 0
	for pageNo := 1; ; pageNo++ {
		vars["page"] = pageNo
		data, err := s.Client.Query(ctx, query, vars)
		if err != nil {
			return err
		}
		var p page
		if err := json.Unmarshal(data, &p); err != nil {
			return err
		}
		for _, raw := range p.Page.Media {
			var stamp struct {
				UpdatedAt int64 `json:"updatedAt"`
			}
			_ = json.Unmarshal(raw, &stamp)
			if q.Season == "" && q.UpdatedSince != nil && stamp.UpdatedAt < q.UpdatedSince.Unix() {
				return nil
			}
			f, err := fetched(raw)
			if err != nil {
				return err
			}
			if err := fn(f); err != nil {
				return err
			}
			seen++
			if q.Limit > 0 && seen >= q.Limit {
				return nil
			}
		}
		if !p.Page.PageInfo.HasNextPage || len(p.Page.Media) == 0 {
			return nil
		}
	}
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
