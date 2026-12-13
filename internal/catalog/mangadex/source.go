package mangadex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/httpapi"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

const (
	// PerPage is MangaDex's page size maximum.
	PerPage = 100
	// maxWindow is MangaDex's offset + limit cap.
	maxWindow = 10000
)

// contentRatings are all of them: MAL lists erotica and pornographic manga
// too, and MangaDex leaves pornographic out unless asked.
var contentRatings = []string{"safe", "suggestive", "erotica", "pornographic"}

var reUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidID says id is a MangaDex manga id (a lowercase UUID).
func ValidID(id string) bool { return reUUID.MatchString(id) }

// Source is MangaDex as a catalog.Source: match-only, batch fetches of 100
// ids, and discovery by updatedAt whose pages carry the full manga.
type Source struct {
	Client  *httpapi.Client
	PerPage int
	// Window is MangaDex's offset + limit cap (tests lower it).
	Window int
}

func NewSource(c *httpapi.Client) *Source {
	return &Source{Client: c, PerPage: PerPage, Window: maxWindow}
}

var (
	_ catalog.Source           = (*Source)(nil)
	_ catalog.BatchFetcher     = (*Source)(nil)
	_ catalog.RecordDiscoverer = (*Source)(nil)
	_ catalog.PayloadFetcher   = (*Source)(nil)
	_ catalog.MatchOnly        = (*Source)(nil)
)

func (s *Source) Name() string { return taxonomy.SourceMangaDex }

func (s *Source) Kinds() []taxonomy.MediaKind { return []taxonomy.MediaKind{taxonomy.MediaWork} }

func (s *Source) Limits() catalog.RateLimit {
	return catalog.RateLimit{PerMinute: s.Client.PerMinute(), Burst: 1}
}

// MatchOnly: MangaDex lists far more than we carry; a manga whose MAL id is
// not ours is skipped.
func (s *Source) MatchOnly() bool { return true }

func (s *Source) perPage() int {
	if s.PerPage <= 0 || s.PerPage > PerPage {
		return PerPage
	}
	return s.PerPage
}

func (s *Source) window() int {
	if s.Window <= 0 || s.Window > maxWindow {
		return maxWindow
	}
	return s.Window
}

func (s *Source) Fetch(ctx context.Context, ref catalog.Ref) (*catalog.Record, error) {
	f, err := s.FetchPayload(ctx, ref)
	if err != nil {
		return nil, err
	}
	return f.Record, nil
}

func (s *Source) FetchPayload(ctx context.Context, ref catalog.Ref) (catalog.Fetched, error) {
	id := strings.ToLower(strings.TrimSpace(ref.SourceID))
	if !ValidID(id) {
		return catalog.Fetched{}, fmt.Errorf("mangadex: bad id %q", ref.SourceID)
	}
	body, err := s.Client.Get(ctx, "/manga/"+id, nil)
	if err != nil {
		return catalog.Fetched{}, err
	}
	var entity struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &entity); err != nil {
		return catalog.Fetched{}, fmt.Errorf("mangadex: decoding manga: %w", err)
	}
	return s.fetched(ctx, entity.Data)
}

// fetched maps one manga object. A refused old numeric MangaUpdates link is
// noted at Debug (the manga gets no MangaUpdates crosswalk).
func (s *Source) fetched(ctx context.Context, raw json.RawMessage) (catalog.Fetched, error) {
	if old := oldMU(raw); old != "" && s.Client != nil && s.Client.Log != nil {
		_, id := updatedAt(raw)
		s.Client.Log.Debug(ctx, "MangaDex %s links MangaUpdates by an old numeric id (%s); no crosswalk", id, old)
	}
	rec, err := MapManga(raw)
	if err != nil {
		return catalog.Fetched{}, err
	}
	payload, err := Payload(raw)
	if err != nil {
		return catalog.Fetched{}, err
	}
	return catalog.Fetched{Record: rec, Payload: payload}, nil
}

type collection struct {
	Data   []json.RawMessage `json:"data"`
	Limit  int               `json:"limit"`
	Offset int               `json:"offset"`
	Total  int               `json:"total"`
}

func (s *Source) list(ctx context.Context, q url.Values) (collection, error) {
	for _, r := range contentRatings {
		q.Add("contentRating[]", r)
	}
	body, err := s.Client.Get(ctx, "/manga", q)
	if err != nil {
		return collection{}, err
	}
	var c collection
	if err := json.Unmarshal(body, &c); err != nil {
		return collection{}, fmt.Errorf("mangadex: decoding manga list: %w", err)
	}
	return c, nil
}

func (s *Source) FetchBatch(ctx context.Context, kind taxonomy.MediaKind, ids []string) ([]catalog.Fetched, error) {
	if kind != taxonomy.MediaWork {
		return nil, fmt.Errorf("mangadex: only works, not %s", kind)
	}
	var out []catalog.Fetched
	for start := 0; start < len(ids); start += PerPage {
		end := min(start+PerPage, len(ids))
		q := url.Values{"limit": {strconv.Itoa(PerPage)}}
		for _, id := range ids[start:end] {
			id = strings.ToLower(strings.TrimSpace(id))
			if !ValidID(id) {
				return out, fmt.Errorf("mangadex: bad id %q", id)
			}
			q.Add("ids[]", id)
		}
		c, err := s.list(ctx, q)
		if err != nil {
			return out, err
		}
		for _, raw := range c.Data {
			f, err := s.fetched(ctx, raw)
			if err != nil {
				// One manga that does not map fails alone.
				_, id := updatedAt(raw)
				f = catalog.Fetched{Record: &catalog.Record{Ref: catalog.Ref{Kind: taxonomy.MediaWork, Source: taxonomy.SourceMangaDex, SourceID: id}}, Err: err}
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

// DiscoverRecords walks every manga MangaDex changed since q.UpdatedSince,
// oldest change first, PerPage at a time.
//
// It pages by key, not by offset: after each page the next request starts
// at the last updatedAt the page held (offset 0), skipping the ids already
// handed on at that instant. Offset paging within one updatedAtSince would
// skip manga whenever one already read is updated during the walk (it moves
// to the end and everything after it shifts back a place), and MangaDex
// refuses offset + limit past 10,000 anyway. Only when a whole page shares
// one instant does the walk page by offset, within that instant. A full
// crosswalk is a walk since a date before MangaDex (2018-01-01).
//
// A manga that does not map is handed on with Fetched.Err set (the sync
// counts it failed and carries on); it never stops the walk.
func (s *Source) DiscoverRecords(ctx context.Context, q catalog.DiscoverQuery, fn func(catalog.Fetched) error) error {
	if q.Kind != taxonomy.MediaWork {
		return fmt.Errorf("mangadex: only works, not %s", q.Kind)
	}
	if q.Season != "" {
		return errors.New("mangadex: no seasons")
	}
	if q.UpdatedSince == nil {
		return errors.New("mangadex: discovery needs an updated-since time")
	}
	since := q.UpdatedSince.UTC().Truncate(time.Second)
	per := s.perPage()
	offset := 0 // only within one instant (a page that all shares since)
	seen := 0
	// handed is the ids already handed on whose updatedAt is since.
	handed := map[string]bool{}
	for {
		query := url.Values{
			"limit":            {strconv.Itoa(per)},
			"offset":           {strconv.Itoa(offset)},
			"order[updatedAt]": {"asc"},
			"updatedAtSince":   {since.Format("2006-01-02T15:04:05")},
		}
		c, err := s.list(ctx, query)
		if err != nil {
			return err
		}
		last := since
		atLast := maps.Clone(handed)
		for _, raw := range c.Data {
			at, id := updatedAt(raw)
			at = at.UTC().Truncate(time.Second)
			if !at.IsZero() {
				switch {
				case at.After(last):
					last, atLast = at, map[string]bool{id: true}
				case at.Equal(last):
					atLast[id] = true
				}
			}
			if handed[id] {
				continue
			}
			f, err := s.fetched(ctx, raw)
			if err != nil {
				f = catalog.Fetched{
					Record: &catalog.Record{
						Ref: catalog.Ref{Kind: taxonomy.MediaWork, Source: taxonomy.SourceMangaDex, SourceID: id},
						URL: "https://mangadex.org/title/" + id,
					},
					Err: err,
				}
			}
			if err := fn(f); err != nil {
				return err
			}
			seen++
			if q.Limit > 0 && seen >= q.Limit {
				return nil
			}
		}
		if len(c.Data) == 0 || offset+len(c.Data) >= c.Total {
			return nil
		}
		if last.After(since) {
			// The next page starts at the last instant this one reached.
			since, offset, handed = last, 0, atLast
			continue
		}
		// The whole page shares since: page through that instant.
		offset += len(c.Data)
		handed = atLast
		if offset+per > s.window() {
			return fmt.Errorf("mangadex: more than %d manga updated at %s; cannot page further", s.window(), since.Format(time.RFC3339))
		}
	}
}

// oldMU is the manga's refused old numeric "mu" link, or "".
func oldMU(raw json.RawMessage) string {
	var m struct {
		Attributes struct {
			Links json.RawMessage `json:"links"`
		} `json:"attributes"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	return ParseLinks(m.Attributes.Links).OldMU
}
