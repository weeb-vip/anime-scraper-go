package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// fakeSource serves records by id; it implements only the Source interface,
// so the syncer's generic paths are exercised.
type fakeSource struct {
	records map[string]*Record
	fetches int
	fail    map[string]error
}

func (s *fakeSource) Name() string                { return "anilist" }
func (s *fakeSource) Kinds() []taxonomy.MediaKind { return []taxonomy.MediaKind{taxonomy.MediaAnime} }
func (s *fakeSource) Limits() RateLimit           { return RateLimit{PerMinute: 60, Burst: 1} }
func (s *fakeSource) Fetch(_ context.Context, ref Ref) (*Record, error) {
	s.fetches++
	if err := s.fail[ref.SourceID]; err != nil {
		return nil, err
	}
	r, ok := s.records[ref.SourceID]
	if !ok {
		return nil, fmt.Errorf("no %s", ref.SourceID)
	}
	return r, nil
}
func (s *fakeSource) Discover(_ context.Context, q DiscoverQuery) ([]Ref, error) {
	var out []Ref
	for _, id := range []string{"1", "2", "3"} {
		if _, ok := s.records[id]; ok {
			out = append(out, Ref{Kind: q.Kind, Source: "anilist", SourceID: id})
		}
	}
	return out, nil
}

func newSyncer(src Source, log logger.Logger) (*Syncer, *fakeData, *fakeMedia) {
	d, m := newFakeData(), newFakeMedia()
	p := NewPipeline(d, m, nil, log)
	p.Merger.Now = func() time.Time { return now }
	return p.Syncer(src), d, m
}

func TestSyncCreatesThenSkipsUnchanged(t *testing.T) {
	rec := animeRecord("1", "1")
	rec.Synopsis = ptr("Synopsis")
	src := &fakeSource{records: map[string]*Record{"1": rec}}
	s, d, m := newSyncer(src, quietLog())

	sum, err := s.Run(context.Background(), SyncOptions{IDs: []string{"1"}, Query: DiscoverQuery{Kind: taxonomy.MediaAnime}})
	require.NoError(t, err)
	assert.Equal(t, Summary{Seen: 1, Created: 1}, sum)
	assert.Equal(t, "Synopsis", m.rows["new-1"][FieldSynopsis])
	stored := d.records[key("anime", "anilist", "1")]
	raw, _ := json.Marshal(rec)
	assert.Equal(t, Hash(raw), stored.Hash)

	// Same payload: no match, no merge, no writes.
	writes := d.writes
	sum, err = s.Run(context.Background(), SyncOptions{IDs: []string{"1"}, Query: DiscoverQuery{Kind: taxonomy.MediaAnime}})
	require.NoError(t, err)
	assert.Equal(t, Summary{Seen: 1, Unchanged: 1}, sum)
	assert.Equal(t, writes, d.writes)
	assert.Len(t, m.created, 1)

	// A changed payload is merged into the same row.
	rec.Synopsis = ptr("Better synopsis")
	sum, err = s.Run(context.Background(), SyncOptions{IDs: []string{"1"}, Query: DiscoverQuery{Kind: taxonomy.MediaAnime}})
	require.NoError(t, err)
	assert.Equal(t, Summary{Seen: 1, Matched: 1, Changed: 1}, sum)
	assert.Equal(t, "Better synopsis", m.rows["new-1"][FieldSynopsis])
	assert.Len(t, m.created, 1)
}

func TestSyncUnchangedButUnmatchedIsFinished(t *testing.T) {
	rec := animeRecord("1", "")
	src := &fakeSource{records: map[string]*Record{"1": rec}}
	s, d, m := newSyncer(src, quietLog())
	// A record stored by an earlier run that died before matching.
	require.NoError(t, s.Store.Save(context.Background(), Fetched{Record: rec}))

	sum, err := s.Run(context.Background(), SyncOptions{IDs: []string{"1"}, Query: DiscoverQuery{Kind: taxonomy.MediaAnime}})
	require.NoError(t, err)
	assert.Equal(t, 1, sum.Created)
	assert.Len(t, m.created, 1)
	assert.Contains(t, d.ids, key("anime", "anilist", "1"))
}

func TestSyncDryRunWritesNothing(t *testing.T) {
	rec := animeRecord("1", "1")
	rec.Synopsis = ptr("Synopsis")
	src := &fakeSource{records: map[string]*Record{"1": rec, "2": animeRecord("2", "")}}
	var logs bytes.Buffer
	s, d, m := newSyncer(src, logger.New(logger.LevelInfo, &logs))
	m.rows["a1"] = Values{FieldSynopsis: "MAL"}
	m.malIDs[1] = "a1"

	sum, err := s.Run(context.Background(), SyncOptions{DryRun: true, Query: DiscoverQuery{Kind: taxonomy.MediaAnime}})
	require.NoError(t, err)
	assert.Equal(t, Summary{Seen: 2, Created: 1, Matched: 1, Changed: 1}, sum)
	assert.Zero(t, d.writes)
	assert.Empty(t, d.ids)
	assert.Empty(t, m.created)
	assert.Empty(t, m.updates)
	out := logs.String()
	assert.Contains(t, out, `[dry-run] anilist:anime:1 "English 1": anime a1 (matched by crossref myanimelist:anime:1)`)
	assert.Contains(t, out, `[dry-run]   synopsis: "MAL" -> "Synopsis" (anilist)`)
	assert.Contains(t, out, `[dry-run] anilist:anime:2 "English 2": would create a new anime`)
}

func TestSyncLimitAndFailures(t *testing.T) {
	src := &fakeSource{
		records: map[string]*Record{"1": animeRecord("1", ""), "2": animeRecord("2", ""), "3": animeRecord("3", "")},
		fail:    map[string]error{"1": errors.New("boom")},
	}
	s, _, _ := newSyncer(src, quietLog())
	sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaAnime, Limit: 1}})
	require.NoError(t, err)
	assert.Equal(t, 1, sum.Seen, "the failed fetch is skipped, then the limit stops the walk")
	assert.Equal(t, 2, src.fetches)
}

func TestSyncStopsOnStopRun(t *testing.T) {
	src := &fakeSource{
		records: map[string]*Record{"1": animeRecord("1", ""), "2": animeRecord("2", "")},
		fail:    map[string]error{"1": fmt.Errorf("x: %w", ErrStopRun)},
	}
	s, _, _ := newSyncer(src, quietLog())
	_, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaAnime}})
	assert.ErrorIs(t, err, ErrStopRun)
	assert.Equal(t, 1, src.fetches)
}

func TestRegistry(t *testing.T) {
	r := NewRegistry(&fakeSource{})
	s, err := r.Get("anilist")
	require.NoError(t, err)
	assert.Equal(t, "anilist", s.Name())
	_, err = r.Get("kitsu")
	assert.Error(t, err)
	assert.Equal(t, []string{"anilist"}, r.Names())
}

// recordingProgress is a TitleProgress that notes each title and how it ended.
type recordingProgress struct {
	begun []string
	ended map[string]error
}

type progressKey struct{}

func (p *recordingProgress) Begin(ctx context.Context, rec *Record) (context.Context, func(error)) {
	id := rec.Ref.SourceID
	p.begun = append(p.begun, id)
	return context.WithValue(ctx, progressKey{}, id), func(err error) {
		if p.ended == nil {
			p.ended = map[string]error{}
		}
		p.ended[id] = err
	}
}

// createFails is media whose inserts fail, so a new title's sync does.
type createFails struct{ *fakeMedia }

func (createFails) Create(context.Context, taxonomy.MediaKind, Seed) (string, error) {
	return "", errors.New("insert refused")
}

func TestSyncReportsEachTitleToProgress(t *testing.T) {
	src := &fakeSource{records: map[string]*Record{"1": animeRecord("1", ""), "2": animeRecord("2", "")}}
	s, _, _ := newSyncer(src, quietLog())
	p := &recordingProgress{}
	s.Progress = p

	sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaAnime}})
	require.NoError(t, err)
	assert.Equal(t, 2, sum.Created)
	assert.Equal(t, []string{"1", "2"}, p.begun)
	assert.Equal(t, map[string]error{"1": nil, "2": nil}, p.ended)
}

func TestSyncReportsAFailedTitleToProgress(t *testing.T) {
	src := &fakeSource{records: map[string]*Record{"1": animeRecord("1", "")}}
	d, m := newFakeData(), newFakeMedia()
	s := NewPipeline(d, createFails{m}, nil, quietLog()).Syncer(src)
	p := &recordingProgress{}
	s.Progress = p

	sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaAnime}})
	require.NoError(t, err)
	assert.Equal(t, 1, sum.Failed)
	require.Error(t, p.ended["1"])
	assert.Contains(t, p.ended["1"].Error(), "insert refused")
}

func TestRecordTitle(t *testing.T) {
	assert.Equal(t, "English 1", animeRecord("1", "").Title())
	assert.Equal(t, "", (&Record{}).Title())
}

// expectingProgress is a recordingProgress that also hears the expected
// title count.
type expectingProgress struct {
	recordingProgress
	expects [][2]any
}

func (p *expectingProgress) Expect(n int, more bool) { p.expects = append(p.expects, [2]any{n, more}) }

// batchSource is a fakeSource that fetches ids in batches, as AniList does;
// unmappable ids come back with Err set.
type batchSource struct {
	fakeSource
	unmappable map[string]bool
}

func (s *batchSource) FetchBatch(_ context.Context, _ taxonomy.MediaKind, ids []string) ([]Fetched, error) {
	var out []Fetched
	for _, id := range ids {
		if r, ok := s.records[id]; ok {
			f := Fetched{Record: r}
			if s.unmappable[id] {
				f.Err = errors.New("unmappable")
			}
			out = append(out, f)
		}
	}
	return out, nil
}

// Only counts that are counts of items are sent: the titles a batch fetch
// returned and could map (ids the source has no title for are none), never
// a generic list of refs or ids (a fetch that fails is no item), and never
// anything from a match-only source (it skips what is not ours).
func TestSyncReportsExpectedTitles(t *testing.T) {
	recs := map[string]*Record{"1": animeRecord("1", ""), "2": animeRecord("2", ""), "3": animeRecord("3", "")}
	run := func(src Source, opts SyncOptions) [][2]any {
		s, _, _ := newSyncer(src, quietLog())
		p := &expectingProgress{}
		s.Progress = p
		_, err := s.Run(context.Background(), opts)
		require.NoError(t, err)
		return p.expects
	}
	batch := &batchSource{fakeSource: fakeSource{records: recs}, unmappable: map[string]bool{"3": true}}
	assert.Equal(t, [][2]any{{2, false}}, run(batch, SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaAnime}, IDs: []string{"1", "2", "3", "404"}}),
		"fetched and mappable: not the id it has no title for, nor the unmappable one")
	assert.Equal(t, [][2]any{{1, false}}, run(batch, SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaAnime, Limit: 1}, IDs: []string{"1", "2"}}), "capped at the limit")

	assert.Empty(t, run(&fakeSource{records: recs}, SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaAnime}}), "listed refs: a failed fetch is no item")
	assert.Empty(t, run(&fakeSource{records: recs}, SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaAnime}, IDs: []string{"1", "3"}}), "ids one at a time")
	assert.Empty(t, run(&matchOnlySource{fakeSource{records: recs}}, SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}, IDs: []string{"1", "3"}}), "match-only --ids")

	// A progress that does not take counts is not asked.
	s, _, _ := newSyncer(batch, quietLog())
	s.Progress = &recordingProgress{}
	_, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaAnime}, IDs: []string{"1"}})
	require.NoError(t, err)
}

// expectSpy is a match-only record discoverer that notes whether the
// Syncer handed it an Expect.
type expectSpy struct {
	matchOnlySource
	gotExpect bool
}

func (s *expectSpy) DiscoverRecords(_ context.Context, q DiscoverQuery, _ func(Fetched) error) error {
	s.gotExpect = q.Expect != nil
	return nil
}

func TestSyncGivesMatchOnlyDiscoveryNoExpect(t *testing.T) {
	spy := &expectSpy{}
	s, _, _ := newSyncer(spy, quietLog())
	s.Progress = &expectingProgress{}
	_, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}})
	require.NoError(t, err)
	assert.False(t, spy.gotExpect, "MangaDex's totals count records that are not ours")
}

func TestExpecterCapsAFloorAtTheLimit(t *testing.T) {
	p := &expectingProgress{}
	e := expecter(p, 100)
	e(40, true)
	e(150, true)
	assert.Equal(t, [][2]any{{40, true}, {100, false}}, p.expects, "a floor past the limit is the limit, settled")
	assert.Nil(t, expecter(&recordingProgress{}, 0))
	assert.Nil(t, expecter(nil, 0))
}
