package anilist

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// fakeTitle is one title in fakeAniList.
type fakeTitle struct {
	id, idMal int
	// start is the fuzzy start date (YYYYMMDD, 00 unknown); 0 for none.
	start     int
	updatedAt int64
	// bogus gives the title a type the mapping refuses.
	bogus bool
	// broken makes the Media unreadable (a string id).
	broken bool
}

func (f fakeTitle) json() string {
	start := `{"year":null,"month":null,"day":null}`
	if f.start != 0 {
		part := func(n int) string {
			if n == 0 {
				return "null"
			}
			return fmt.Sprint(n)
		}
		start = fmt.Sprintf(`{"year":%s,"month":%s,"day":%s}`, part(f.start/10000), part(f.start/100%100), part(f.start%100))
	}
	mal := "null"
	if f.idMal != 0 {
		mal = fmt.Sprint(f.idMal)
	}
	if f.broken {
		return `{"id":"broken","type":"ANIME"}`
	}
	typ := "ANIME"
	if f.bogus {
		typ = "BOGUS"
	}
	return fmt.Sprintf(`{"id":%d,"idMal":%s,"type":"%s","title":{"romaji":"T%d"},"coverImage":{},"relations":{"edges":[]},"updatedAt":%d,"startDate":%s}`,
		f.id, mal, typ, f.id, f.updatedAt, start)
}

// fakeAniList answers the discovery queries from titles the way AniList
// does: filters, sorts, pages, and refuses any page past maxResults with
// the recorded 400 (testdata/page_depth_error.json).
type fakeAniList struct {
	t          *testing.T
	titles     []fakeTitle
	maxResults int
	// quietCap answers hasNextPage: false on the last page AniList serves,
	// even when there are more.
	quietCap bool
	// fail, when set, is the status to answer a request with (0: answer).
	fail func(req gqlRequest) int

	mu   sync.Mutex
	seen []gqlRequest
}

func (f *fakeAniList) serve() *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		require.NoError(f.t, json.NewDecoder(r.Body).Decode(&req))
		f.mu.Lock()
		f.seen = append(f.seen, req)
		f.mu.Unlock()
		num := func(k string) int { n, _ := req.Variables[k].(float64); return int(n) }
		pageNo, per := num("page"), num("perPage")
		if f.fail != nil {
			if code := f.fail(req); code != 0 {
				w.WriteHeader(code)
				_, _ = w.Write([]byte(`{"data":null,"errors":[{"message":"failed","status":` + fmt.Sprint(code) + `}]}`))
				return
			}
		}
		if pageNo*per > f.maxResults {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write(fixture(f.t, "page_depth_error.json"))
			return
		}
		var keep func(fakeTitle) bool
		less := func(a, b fakeTitle) bool { return a.id < b.id }
		switch {
		case strings.Contains(req.Query, "sort: ID") && strings.Contains(req.Query, "startDate_"):
			gt, lt := -1, maxFuzzyDate
			if strings.Contains(req.Query, "startDate_greater: $greater") {
				gt = num("greater")
			}
			if strings.Contains(req.Query, "startDate_lesser: $lesser") {
				lt = num("lesser")
			}
			keep = func(m fakeTitle) bool { return m.start != 0 && m.start > gt && m.start < lt }
		case strings.Contains(req.Query, "startDate: null"):
			keep = func(m fakeTitle) bool { return m.start == 0 }
		case strings.Contains(req.Query, "idMal_in: $malIDs"):
			want := map[int]bool{}
			for _, v := range req.Variables["malIDs"].([]any) {
				want[int(v.(float64))] = true
			}
			keep = func(m fakeTitle) bool { return want[m.idMal] }
		case strings.Contains(req.Query, "UPDATED_AT_DESC"):
			keep = func(fakeTitle) bool { return true }
			less = func(a, b fakeTitle) bool { return a.updatedAt > b.updatedAt }
		default:
			f.t.Errorf("unexpected query %s", req.Query)
			return
		}
		var match []fakeTitle
		for _, m := range f.titles {
			if keep(m) {
				match = append(match, m)
			}
		}
		sort.SliceStable(match, func(i, j int) bool { return less(match[i], match[j]) })
		from := min((pageNo-1)*per, len(match))
		to := min(from+per, len(match))
		var parts []string
		for _, m := range match[from:to] {
			parts = append(parts, m.json())
		}
		next := to < len(match)
		if f.quietCap && pageNo*per >= f.maxResults {
			next = false
		}
		// AniList's total reads at most its cap (5000) for a bigger set.
		total := min(len(match), f.maxResults)
		_, _ = fmt.Fprintf(w, `{"data":{"Page":{"pageInfo":{"hasNextPage":%t,"total":%d},"media":[%s]}}}`, next, total, strings.Join(parts, ","))
	}))
	f.t.Cleanup(srv.Close)
	return srv
}

func (f *fakeAniList) requests() []gqlRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]gqlRequest(nil), f.seen...)
}

// loggedSource is a Source on srv whose log lines (Info and up) land in the
// returned buffer.
func loggedSource(t *testing.T, url string) (*Source, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	c := NewClient(60, logger.New(logger.LevelInfo, &syncWriter{w: &buf}))
	c.Endpoint = url
	c.limiter = rate.NewLimiter(rate.Inf, 1)
	c.ServerBackoff, c.RefusalBackoff = time.Millisecond, time.Millisecond
	return NewSource(c), &buf
}

type syncWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

func collect(t *testing.T, src *Source, q catalog.DiscoverQuery) ([]string, error) {
	t.Helper()
	var got []string
	err := src.DiscoverRecords(context.Background(), q, func(f catalog.Fetched) error {
		got = append(got, f.Record.Ref.SourceID)
		return nil
	})
	return got, err
}

// Production, 2026-12-13: "--updated-since 1970-01-01" stopped at 5,000
// titles. AniList answers at most page 100 of 50 for a query: the walk must
// stop there, say so with a Warn, and not ask for page 101 (a 400).
func TestUpdatedSinceStopsAtTheResultCapAndWarns(t *testing.T) {
	fake := &fakeAniList{t: t, maxResults: MaxResults}
	for i := 1; i <= MaxResults+120; i++ {
		fake.titles = append(fake.titles, fakeTitle{id: i, updatedAt: 1797000000 + int64(i)})
	}
	src, logs := loggedSource(t, fake.serve().URL)
	since := time.Unix(0, 0)
	got, err := collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, UpdatedSince: &since})
	require.NoError(t, err, "page 101 was asked for")
	assert.Len(t, got, MaxResults)
	assert.Len(t, fake.requests(), MaxResults/PerPage, "never past page 100")
	assert.Contains(t, logs.String(), "WARN")
	assert.Contains(t, logs.String(), "AniList has more than 5000 anime titles changed since 1970-01-01T00:00:00Z, its result cap: the rest were not synced (sync anilist --all walks everything)")
	assert.Equal(t, []string{"anime titles changed since 1970-01-01T00:00:00Z"}, src.Problems().Capped, "the run ends with a Warn and exits 1")
}

// AniList said hasNextPage: true on page 100 (2026-12-13); a full page 100
// is the cap even if it ever says false.
func TestFullLastPageIsTheCapWhateverHasNextPageSays(t *testing.T) {
	fake := &fakeAniList{t: t, maxResults: MaxResults, quietCap: true}
	for i := 1; i <= MaxResults+10; i++ {
		fake.titles = append(fake.titles, fakeTitle{id: i, updatedAt: 1797000000 + int64(i)})
	}
	src, logs := loggedSource(t, fake.serve().URL)
	since := time.Unix(0, 0)
	got, err := collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, UpdatedSince: &since})
	require.NoError(t, err)
	assert.Len(t, got, MaxResults)
	assert.Contains(t, logs.String(), "AniList has more than 5000 anime titles changed since")

	all, src2, logs2 := fullWalkFake(t)
	all.quietCap = true
	got, err = collect(t, src2, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, All: true})
	require.NoError(t, err)
	assert.Len(t, got, len(all.titles)-1, "the capped windows were still split")
	assert.Contains(t, logs2.String(), "titles starting in 2020 reach its 4-result cap")
}

func TestUpdatedSinceUnderTheCapDoesNotWarn(t *testing.T) {
	fake := &fakeAniList{t: t, maxResults: MaxResults}
	for i := 1; i <= 120; i++ {
		fake.titles = append(fake.titles, fakeTitle{id: i, updatedAt: int64(i)})
	}
	src, logs := loggedSource(t, fake.serve().URL)
	since := time.Unix(21, 0)
	got, err := collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, UpdatedSince: &since})
	require.NoError(t, err)
	assert.Len(t, got, 100, "stops at the first older title")
	assert.NotContains(t, logs.String(), "WARN")
}

// fullWalkFake is a catalog with a cap of 4 titles a query (2 a page).
func fullWalkFake(t *testing.T) (*fakeAniList, *Source, *bytes.Buffer) {
	fake := &fakeAniList{t: t, maxResults: 4}
	id := 0
	add := func(start, n int) {
		for range n {
			id++
			fake.titles = append(fake.titles, fakeTitle{id: id, idMal: 1000 + id, start: start})
		}
	}
	add(0, 2)        // no start date
	add(19350000, 1) // before 1940, year only
	add(19850412, 3) // one window, under the cap
	add(20200000, 2) // 2020, month unknown
	add(20200300, 1) // March 2020, day unknown
	add(20200301, 5) // one day past the cap: one is lost
	add(20200315, 1) // the same month
	add(20201300, 1) // an impossible month still falls in 2020
	add(20201231, 1) // December
	add(20400101, 1) // after the last yearly window
	add(99999999, 1) // the very end
	src, logs := loggedSource(t, fake.serve().URL)
	src.PerPage, src.MaxResults = 2, 4
	src.Now = func() time.Time { return time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC) }
	return fake, src, logs
}

func TestWalkAllSplitsCappedWindows(t *testing.T) {
	fake, src, logs := fullWalkFake(t)
	got, err := collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, All: true})
	require.NoError(t, err)

	seen := map[string]int{}
	for _, id := range got {
		seen[id]++
	}
	for id, n := range seen {
		assert.Equal(t, 1, n, "title %s handed over once", id)
	}
	var missing []string
	for _, m := range fake.titles {
		if seen[fmt.Sprint(m.id)] == 0 {
			missing = append(missing, fmt.Sprint(m.id))
		}
	}
	assert.Len(t, got, len(fake.titles)-1)
	require.Len(t, missing, 1, "only the fifth title of the over-cap day")
	assert.Equal(t, "14", missing[0])

	reqs := fake.requests()
	assert.Contains(t, reqs[0].Query, "startDate: null", "titles with no start date first")
	assert.NotContains(t, reqs[1].Query, "startDate_greater", "the first window has no lower bound")
	assert.NotContains(t, reqs[1].Variables, "greater")
	assert.Equal(t, 19400000.0, reqs[1].Variables["lesser"])
	last := reqs[len(reqs)-1]
	assert.NotContains(t, last.Query, "startDate_lesser", "the last window has no upper bound")
	assert.NotContains(t, last.Variables, "lesser")
	assert.Equal(t, 20299999.0, last.Variables["greater"])
	for _, r := range reqs {
		for _, k := range []string{"greater", "lesser"} {
			if v, ok := r.Variables[k]; ok {
				assert.Greater(t, v, 0.0)
				assert.Less(t, v, float64(maxFuzzyDate))
			}
		}
	}
	for _, r := range reqs {
		assert.LessOrEqual(t, r.Variables["page"], 2.0, "never past the cap")
	}

	out := logs.String()
	assert.Contains(t, out, "titles starting in 2020 reach its 4-result cap: walking them as 13 smaller windows")
	assert.Contains(t, out, "titles starting in 2020-03 reach its 4-result cap: walking them as 32 smaller windows")
	assert.Contains(t, out, "more than 4 anime titles starting on 2020-03-01, its result cap: the rest were not synced (a single date: it cannot be split further)")
	assert.Equal(t, Problems{Capped: []string{"anime titles starting on 2020-03-01"}}, src.Problems())
	assert.Contains(t, out, "Walked AniList's anime: 18 titles, with 1 windows skipped or cut short")
	assert.Equal(t, 1, strings.Count(out, "WARN"), "a split that recovers is not a warning")
}

func TestYearWalksOneStartDateWindow(t *testing.T) {
	fake, src, logs := fullWalkFake(t)
	got, err := collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, Year: 2020})
	require.NoError(t, err)

	var want []string
	for _, m := range fake.titles {
		if m.start >= 20200000 && m.start < 20210000 && m.id != 14 {
			want = append(want, fmt.Sprint(m.id))
		}
	}
	sort.Strings(want)
	sort.Strings(got)
	assert.Equal(t, want, got, "2020's titles, split past the cap, less the over-cap day's fifth")

	reqs := fake.requests()
	assert.NotContains(t, reqs[0].Query, "startDate: null", "no undated pass")
	assert.Equal(t, 20199999.0, reqs[0].Variables["greater"])
	assert.Equal(t, 20210000.0, reqs[0].Variables["lesser"])
	for _, r := range reqs {
		assert.GreaterOrEqual(t, r.Variables["greater"], 20199999.0)
		assert.LessOrEqual(t, r.Variables["lesser"], 20210000.0)
	}
	out := logs.String()
	assert.Contains(t, out, "titles starting in 2020 reach its 4-result cap")
	assert.Contains(t, out, "Walked AniList's anime starting in 2020:")
	assert.Equal(t, Problems{Capped: []string{"anime titles starting on 2020-03-01"}}, src.Problems())
}

func TestWalkAllHonoursLimit(t *testing.T) {
	_, src, _ := fullWalkFake(t)
	got, err := collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, All: true, Limit: 5})
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "2", "3", "4", "5"}, got)
}

func TestWalkAllWarnsWhenNoStartDateIsCapped(t *testing.T) {
	fake := &fakeAniList{t: t, maxResults: 2}
	for i := 1; i <= 3; i++ {
		fake.titles = append(fake.titles, fakeTitle{id: i})
	}
	src, logs := loggedSource(t, fake.serve().URL)
	src.PerPage, src.MaxResults = 2, 2
	got, err := collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaWork, All: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "2"}, got)
	assert.Contains(t, logs.String(), "more than 2 work titles with no start date")
	assert.Equal(t, []string{"work titles with no start date"}, src.Problems().Capped)
	assert.Equal(t, "MANGA", fake.requests()[0].Variables["type"])
}

// The recorded answers (2026-12-13): startDate: null selects the titles with
// no start date, the first window (no lower bound) holds the pre-1940
// titles and the last (no upper bound) those after 2029.
func TestWalkAllRecordedNoStartDateAndFirstWindow(t *testing.T) {
	var mu sync.Mutex
	var seen []gqlRequest
	empty := []byte(`{"data":{"Page":{"pageInfo":{"hasNextPage":false},"media":[]}}}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		mu.Lock()
		seen = append(seen, req)
		mu.Unlock()
		switch {
		case req.Variables["page"] != 1.0:
			_, _ = w.Write(empty)
		case strings.Contains(req.Query, "startDate: null"):
			_, _ = w.Write(fixture(t, "no_start_date_anime_p1.json"))
		case req.Variables["lesser"] == 19400000.0:
			assert.NotContains(t, req.Query, "startDate_greater")
			_, _ = w.Write(fixture(t, "start_before_1940_anime_p1.json"))
		case !strings.Contains(req.Query, "startDate_lesser"):
			assert.Equal(t, 20299999.0, req.Variables["greater"])
			_, _ = w.Write(fixture(t, "start_after_2029_anime_p1.json"))
		default:
			_, _ = w.Write(empty)
		}
	}))
	t.Cleanup(srv.Close)
	src, _ := loggedSource(t, srv.URL)
	src.Now = func() time.Time { return time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC) }

	var recs []*catalog.Record
	err := src.DiscoverRecords(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, All: true},
		func(f catalog.Fetched) error { recs = append(recs, f.Record); return nil })
	require.NoError(t, err)
	require.Len(t, recs, 8)
	for _, r := range recs[:3] {
		assert.Nil(t, r.StartDate, r.Ref.SourceID)
	}
	assert.Equal(t, "5793", recs[0].Ref.SourceID)
	assert.Equal(t, &catalog.Date{Year: 1933, Month: 12, Day: 31}, recs[3].StartDate)
	assert.Equal(t, &catalog.Date{Year: 1929}, recs[4].StartDate)
	assert.Equal(t, &catalog.Date{Year: 2030}, recs[6].StartDate)
	assert.Equal(t, &catalog.Date{Year: 2033}, recs[7].StartDate)
	// null, its page 2, 1940's first window and page 2, then a request for
	// each year 1940-2029 and one after.
	assert.Len(t, seen, 2+2+(2029-1940+1)+1)
}

func TestDiscoverByMalIDsBatchesOf50(t *testing.T) {
	var mu sync.Mutex
	var batches [][]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		require.Contains(t, req.Query, "idMal_in: $malIDs")
		ids := req.Variables["malIDs"].([]any)
		mu.Lock()
		batches = append(batches, ids)
		mu.Unlock()
		if ids[0] == 1.0 {
			// Recorded: MAL ids 1-50, of which AniList has 32.
			_, _ = w.Write(fixture(t, "by_mal_ids_1_50_anime.json"))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"Page":{"pageInfo":{"hasNextPage":false},"media":[]}}}`))
	}))
	t.Cleanup(srv.Close)
	src, logs := loggedSource(t, srv.URL)

	var mal []int
	for i := 1; i <= 120; i++ {
		mal = append(mal, i)
	}
	var got []*catalog.Record
	err := src.DiscoverRecords(context.Background(), catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, MalIDs: mal},
		func(f catalog.Fetched) error { got = append(got, f.Record); return nil })
	require.NoError(t, err)
	require.Len(t, batches, 3)
	assert.Len(t, batches[0], 50)
	assert.Len(t, batches[1], 50)
	assert.Len(t, batches[2], 20)
	assert.Equal(t, 51.0, batches[1][0])
	require.Len(t, got, 32)
	assert.Equal(t, []catalog.Ref{{Kind: taxonomy.MediaAnime, Source: "myanimelist", SourceID: "1"}}, got[0].CrossRefs, "matched by crossref")
	assert.Contains(t, logs.String(), "88 of 120 MAL anime ids have no AniList title")
}

func TestDiscoverByMalIDsFollowsPages(t *testing.T) {
	// Two AniList titles can name one MAL id: a batch is paged like any query.
	fake := &fakeAniList{t: t, maxResults: MaxResults, titles: []fakeTitle{{id: 1, idMal: 7}, {id: 2, idMal: 7}, {id: 3, idMal: 8}}}
	src, logs := loggedSource(t, fake.serve().URL)
	src.PerPage = 2
	got, err := collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, MalIDs: []int{7, 8}})
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "2", "3"}, got)
	assert.Len(t, fake.requests(), 2)
	assert.NotContains(t, logs.String(), "no AniList title")
}

func TestWindowSplitCoversTheWindow(t *testing.T) {
	cases := map[window]int{
		{20200000, 20210000}:         13, // a year
		{20200300, 20200400}:         32, // a month
		{0, 19400000}:                2,  // years before 1940
		{20300000, 20310000 + 20000}: 2,
		{20200301, 20200309}:         2,
		{20200301, 20200302}:         0, // one date
	}
	for w, n := range cases {
		parts := w.split()
		require.Len(t, parts, n, w.String())
		if n == 0 {
			continue
		}
		assert.Equal(t, w.lo, parts[0].lo, w.String())
		assert.Equal(t, w.hi, parts[n-1].hi, w.String())
		for i := 1; i < n; i++ {
			assert.Equal(t, parts[i-1].hi, parts[i].lo, "%s: contiguous", w)
			assert.Less(t, parts[i].lo, parts[i].hi)
		}
	}
	assert.Equal(t, window{0, 9700000}, window{0, 19400000}.split()[0], "halves on a year boundary")
	year := window{20200000, 20210000}.split()
	assert.Equal(t, window{20200000, 20200100}, year[0], "month unknown")
	assert.Equal(t, window{20201200, 20210000}, year[12], "December and anything later")
}

func TestStartWindows(t *testing.T) {
	ws := startWindows(2026)
	assert.Equal(t, window{0, 19400000}, ws[0])
	assert.Equal(t, window{19400000, 19410000}, ws[1])
	assert.Equal(t, window{20290000, 20300000}, ws[len(ws)-2])
	assert.Equal(t, window{20300000, maxFuzzyDate}, ws[len(ws)-1])
	for i := 1; i < len(ws); i++ {
		assert.Equal(t, ws[i-1].hi, ws[i].lo)
	}
	assert.Equal(t, "in 2020", window{20200000, 20210000}.String())
	assert.Equal(t, "in 2020-03", window{20200300, 20200400}.String())
	assert.Equal(t, "on 2020-03-01", window{20200301, 20200302}.String())
	assert.Equal(t, "from 0000-00-00 to before 1940-00-00", ws[0].String())
}

func TestWalkAllWarnsAndGoesOnPastAnUnmappableTitle(t *testing.T) {
	fake, src, logs := fullWalkFake(t)
	fake.titles = append(fake.titles, fakeTitle{id: 100, start: 19850413, bogus: true})
	got, err := collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, All: true})
	require.NoError(t, err)
	assert.Len(t, got, len(fake.titles)-2, "all but the unmappable one and the over-cap day's fifth")
	assert.Contains(t, got, "18", "titles after it are synced")
	assert.Contains(t, logs.String(), "Could not map AniList title 100")
	assert.Equal(t, []int{100}, src.Problems().Unmapped)
	assert.Contains(t, src.Problems().String(), "1 titles could not be mapped (AniList ids [100])")
}

func TestWalkAllSkipsAWindowWhosePageFails(t *testing.T) {
	fake, src, logs := fullWalkFake(t)
	fake.fail = func(req gqlRequest) int {
		if req.Variables["lesser"] == 19860000.0 {
			return http.StatusBadGateway // 1985, after every retry
		}
		return 0
	}
	got, err := collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, All: true})
	require.NoError(t, err)
	assert.Len(t, got, len(fake.titles)-1-3, "1985's three are skipped")
	assert.Contains(t, got, "19", "the walk went on to the last window")
	p := src.Problems()
	require.Len(t, p.Skipped, 1)
	assert.Contains(t, p.Skipped[0], "anime titles starting in 1985 from page 1 (anilist: HTTP 502 after 5 tries)")
	assert.Contains(t, logs.String(), "WARN")
	assert.Contains(t, logs.String(), "Skipped AniList anime titles starting in 1985")
}

func TestWalkStopsOnRefusals(t *testing.T) {
	fake, src, _ := fullWalkFake(t)
	fake.fail = func(req gqlRequest) int {
		if req.Variables["lesser"] == 19860000.0 {
			return http.StatusTooManyRequests
		}
		return 0
	}
	_, err := collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, All: true})
	assert.ErrorIs(t, err, catalog.ErrStopRun, "refusals still stop the run")
	assert.Empty(t, src.Problems().Skipped)
}

func TestDiscoverByMalIDsSkipsAFailedBatch(t *testing.T) {
	fake := &fakeAniList{t: t, maxResults: MaxResults, titles: []fakeTitle{{id: 1, idMal: 7}, {id: 2, idMal: 60}, {id: 3, idMal: 60, bogus: true}}}
	fake.fail = func(req gqlRequest) int {
		if req.Variables["malIDs"].([]any)[0] == 1.0 {
			return http.StatusBadRequest
		}
		return 0
	}
	src, logs := loggedSource(t, fake.serve().URL)
	var mal []int
	for i := 1; i <= 60; i++ {
		mal = append(mal, i)
	}
	got, err := collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, MalIDs: mal})
	require.NoError(t, err)
	assert.Equal(t, []string{"2"}, got)
	assert.Equal(t, Problems{Unmapped: []int{3}, Skipped: []string{"anime for MAL ids 1-50 from page 1 (anilist: HTTP 400: failed)"}}, src.Problems())
	assert.Contains(t, logs.String(), "9 of 60 MAL anime ids have no AniList title", "the failed batch is not reported missing")

	// A later discovery starts with no problems.
	_, err = collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, MalIDs: []int{60}})
	require.NoError(t, err)
	assert.Equal(t, Problems{Unmapped: []int{3}}, src.Problems())
}

func TestWalkAllGoesOnWhenTheNoStartDatePassFails(t *testing.T) {
	fake, src, logs := fullWalkFake(t)
	fake.fail = func(req gqlRequest) int {
		if strings.Contains(req.Query, "startDate: null") {
			return http.StatusBadGateway
		}
		return 0
	}
	got, err := collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, All: true})
	require.NoError(t, err)
	assert.Len(t, got, len(fake.titles)-2-1, "every dated title but the over-cap day's fifth")
	assert.Contains(t, got, "19")
	p := src.Problems()
	require.Len(t, p.Skipped, 1)
	assert.Contains(t, p.Skipped[0], "anime titles with no start date from page 1")
	assert.Len(t, p.Capped, 1)
	assert.Contains(t, logs.String(), "with 2 windows skipped or cut short")
	assert.NotContains(t, logs.String(), "Walked every AniList")
}

func TestWalkAllSaysSoWhenNothingWasLeftOut(t *testing.T) {
	fake := &fakeAniList{t: t, maxResults: 4, titles: []fakeTitle{{id: 1}, {id: 2, start: 20200101}}}
	src, logs := loggedSource(t, fake.serve().URL)
	src.PerPage, src.MaxResults = 2, 4
	got, err := collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, All: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "2"}, got)
	assert.True(t, src.Problems().Empty())
	assert.Contains(t, logs.String(), "Walked every AniList anime: 2 titles")
}

func TestUnreadableMediaIsWarnedAndSkipped(t *testing.T) {
	fake := &fakeAniList{t: t, maxResults: 4, titles: []fakeTitle{
		{id: 1, start: 20200101, broken: true}, {id: 2, start: 20200101}, {id: 3, start: 20200101, broken: true},
	}}
	src, logs := loggedSource(t, fake.serve().URL)
	src.PerPage, src.MaxResults = 2, 4
	got, err := collect(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, All: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"2"}, got)
	p := src.Problems()
	// Both reported: an unreadable title is not remembered as id 0, which
	// would pass the second over as already synced.
	require.Len(t, p.Skipped, 2)
	assert.Contains(t, p.Skipped[0], "an unreadable AniList title at page 1, title 1")
	assert.Contains(t, p.Skipped[1], "an unreadable AniList title at page 2, title 1")
	assert.Contains(t, logs.String(), "Skipped an unreadable AniList title at page 1, title 1")
}

type expected struct {
	n    int
	more bool
}

// collectExpecting is collect, also keeping what the walk reported through
// DiscoverQuery.Expect.
func collectExpecting(t *testing.T, src *Source, q catalog.DiscoverQuery) ([]string, []expected) {
	t.Helper()
	var reports []expected
	q.Expect = func(n int, more bool) { reports = append(reports, expected{n, more}) }
	got, err := collect(t, src, q)
	require.NoError(t, err)
	return got, reports
}

// The full walk's expected count is the windows' totals so far, a floor
// (more) until the last window has given its own; a capped window stands for
// at least its capped total until its parts are all walked. It never goes
// down, and it ends at what was synced.
func TestWalkAllReportsExpectedTitles(t *testing.T) {
	_, src, _ := fullWalkFake(t)
	got, reports := collectExpecting(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, All: true})
	require.NotEmpty(t, reports)
	assert.Equal(t, expected{len(got), false}, reports[len(reports)-1], "ends at the titles synced, no more to come")
	assert.Equal(t, expected{2, true}, reports[0], "the undated titles, with every window still to come")
	for i, r := range reports[:len(reports)-1] {
		assert.True(t, r.more, "report %d is a floor", i)
	}
	for i := 1; i < len(reports); i++ {
		assert.GreaterOrEqual(t, reports[i].n, reports[i-1].n, "never goes down (report %d)", i)
	}
	assert.Contains(t, reports, expected{2 + 1 + 3 + 4, true}, "2020 past the cap stands for at least 4")
}

func TestYearReportsExpectedTitles(t *testing.T) {
	_, src, _ := fullWalkFake(t)
	got, reports := collectExpecting(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, Year: 2020})
	assert.Equal(t, expected{4, true}, reports[0], "the year reached the cap: at least 4")
	assert.Equal(t, expected{len(got), false}, reports[len(reports)-1])
}

// From the catalogue, each MAL id is one title until its batch's total says
// how many AniList has: an estimate, not a floor.
func TestMalIDsReportExpectedTitles(t *testing.T) {
	fake := &fakeAniList{t: t, maxResults: MaxResults}
	for i := 1; i <= 3; i++ {
		fake.titles = append(fake.titles, fakeTitle{id: i, idMal: 1000 + i})
	}
	src, _ := loggedSource(t, fake.serve().URL)
	got, reports := collectExpecting(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, MalIDs: []int{1001, 1002, 1003, 9999}})
	assert.Len(t, got, 3)
	assert.Equal(t, []expected{{4, false}, {3, false}}, reports)
}

func TestUpdatedSinceReportsNoExpectedTitles(t *testing.T) {
	fake := &fakeAniList{t: t, maxResults: MaxResults}
	for i := 1; i <= 10; i++ {
		fake.titles = append(fake.titles, fakeTitle{id: i, updatedAt: int64(i)})
	}
	src, _ := loggedSource(t, fake.serve().URL)
	since := time.Unix(5, 0)
	_, reports := collectExpecting(t, src, catalog.DiscoverQuery{Kind: taxonomy.MediaAnime, UpdatedSince: &since})
	assert.Empty(t, reports, "the query's total is every title, not those changed since")
}
