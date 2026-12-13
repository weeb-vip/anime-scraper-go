package catalog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// listedSource is a match-only source without a listing of its own, like
// MangaUpdates: it syncs the ids external_id holds for it, least recently
// tried first.
type listedSource struct {
	data    *fakeData
	records map[string]*Record
	fail    map[string]error
	asked   []string
}

func (s *listedSource) Name() string                { return taxonomy.SourceMangaUpdate }
func (s *listedSource) Kinds() []taxonomy.MediaKind { return []taxonomy.MediaKind{taxonomy.MediaWork} }
func (s *listedSource) Limits() RateLimit           { return RateLimit{PerMinute: 60, Burst: 1} }
func (s *listedSource) MatchOnly() bool             { return true }
func (s *listedSource) Fetch(_ context.Context, ref Ref) (*Record, error) {
	s.asked = append(s.asked, ref.SourceID)
	if err := s.fail[ref.SourceID]; err != nil {
		return nil, err
	}
	return s.records[ref.SourceID], nil
}
func (s *listedSource) Discover(ctx context.Context, q DiscoverQuery) ([]Ref, error) {
	ids, err := s.data.SourceIDs(ctx, string(q.Kind), taxonomy.SourceMangaUpdate, q.Limit)
	var out []Ref
	for _, id := range ids {
		out = append(out, Ref{Kind: q.Kind, Source: taxonomy.SourceMangaUpdate, SourceID: id})
	}
	return out, err
}

func muRecord(id string) *Record {
	return &Record{
		Ref:    Ref{Kind: taxonomy.MediaWork, Source: taxonomy.SourceMangaUpdate, SourceID: id},
		Titles: []Title{{Lang: "en", Text: "Series " + id}},
		Status: ptr("FINISHED"),
	}
}

func newListed(t *testing.T, log logger.Logger, ids ...string) (*Syncer, *listedSource, *fakeData) {
	t.Helper()
	d, m := newFakeData(), newFakeMedia()
	src := &listedSource{data: d, records: map[string]*Record{}, fail: map[string]error{}}
	for i, id := range ids {
		work := fmt.Sprintf("w%d", i)
		m.rows[work] = Values{}
		_, err := d.LinkExternalID(context.Background(), &external_id.ExternalID{MediaKind: "work", Source: taxonomy.SourceMangaUpdate, SourceID: id, MediaID: work, MatchedBy: external_id.MatchedCrossRef})
		require.NoError(t, err)
		src.records[id] = muRecord(id)
	}
	p := NewPipeline(d, m, nil, log)
	p.Merger.Now = func() time.Time { return now }
	// Through the transaction path, as app.go wires it.
	p.Tx = (&fakeTx{repos: Repos{Data: d, Media: m}}).run
	return p.Syncer(src), src, d
}

// Unchanged series are still tried, so --limit N walks on through the
// crosswalk instead of refetching the same N every run.
func TestListedSyncRotatesUnchangedSeries(t *testing.T) {
	s, src, _ := newListed(t, quietLog(), "1", "2", "3")
	opts := SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}}
	_, err := s.Run(context.Background(), opts) // stores all three
	require.NoError(t, err)

	src.asked = nil
	opts.Query.Limit = 2
	for i := 0; i < 3; i++ {
		sum, err := s.Run(context.Background(), opts)
		require.NoError(t, err)
		assert.Equal(t, 2, sum.Unchanged)
	}
	assert.Equal(t, []string{"1", "2", "3", "1", "2", "3"}, src.asked)
}

// A series that cannot be fetched moves to the back too, and counts as a
// failed title (the run exits non-zero).
func TestListedSyncRecordsFailures(t *testing.T) {
	s, src, d := newListed(t, quietLog(), "1", "2", "3")
	src.fail["1"] = errors.New("mangaupdates: mapping: no title")

	opts := SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}}
	sum, err := s.Run(context.Background(), opts)
	require.NoError(t, err)
	assert.Equal(t, 1, sum.Failed, "a fetch that failed is a failed title")
	_, kept := d.ids[key("work", "mangaupdates", "1")]
	assert.True(t, kept, "a failed fetch keeps its row")

	// Next run with --limit 1: "1" (failed) was tried first, so it is still
	// first; once tried again it goes behind the others.
	src.asked = nil
	opts.Query.Limit = 1
	for i := 0; i < 2; i++ {
		_, err = s.Run(context.Background(), opts)
		require.NoError(t, err)
	}
	assert.Equal(t, []string{"1", "2"}, src.asked)
	assert.Contains(t, d.touched, "1")
}

// One "gone" answer is not believed: the row stays and is tried again. A
// second in a row retires it (softly: the row stays, marked, out of the
// queue). A successful fetch in between starts the count again.
func TestListedSyncRetiresOnlyOnTheSecondGone(t *testing.T) {
	var logs bytes.Buffer
	s, src, d := newListed(t, logger.New(logger.LevelInfo, &logs), "1", "2")
	gone := fmt.Errorf("mangaupdates: series 2: %w", ErrGone)
	opts := SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}}
	row := func() external_id.ExternalID { return d.ids[key("work", "mangaupdates", "2")] }

	src.fail["2"] = gone
	sum, err := s.Run(context.Background(), opts)
	require.NoError(t, err)
	assert.Equal(t, 0, sum.Failed, "a gone answer is not a failure")
	assert.Equal(t, 1, row().GoneCount)
	assert.Nil(t, row().RetiredAt, "one answer keeps the row")
	assert.Contains(t, logs.String(), "INFO [ScraperCommandModule] mangaupdates:work:2 (work w1) answered as gone")

	// It answers after all: the count starts again.
	delete(src.fail, "2")
	_, err = s.Run(context.Background(), opts)
	require.NoError(t, err)
	assert.Equal(t, 0, row().GoneCount)

	src.fail["2"] = gone
	_, err = s.Run(context.Background(), opts)
	require.NoError(t, err)
	assert.Nil(t, row().RetiredAt, "gone once since it last answered")
	_, err = s.Run(context.Background(), opts)
	require.NoError(t, err)
	assert.NotNil(t, row().RetiredAt, "gone twice in a row: retired")
	assert.Equal(t, "w1", row().MediaID, "the row stays")
	assert.Contains(t, logs.String(), "INFO [ScraperCommandModule] Retired mangaupdates:work:2 from work w1")
	assert.NotContains(t, logs.String(), "WARN")
	ids, err := d.SourceIDs(context.Background(), "work", "mangaupdates", 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"1"}, ids, "a retired id is not synced")
}

// An outage that answers "gone" for everything: each run stops at the
// fifth gone answer in a row, before marking it, so across two runs every
// id is marked at most once and nothing is retired.
func TestListedSyncOutageRetiresNothing(t *testing.T) {
	ids := []string{"1", "2", "3", "4", "5", "6", "7", "8"}
	s, src, d := newListed(t, quietLog(), ids...)
	for _, id := range ids {
		src.fail[id] = fmt.Errorf("mangaupdates: series %s: %w", id, ErrGone)
	}
	opts := SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}}
	for run := 0; run < 2; run++ {
		_, err := s.Run(context.Background(), opts)
		require.ErrorIs(t, err, ErrStopRun, "run %d", run+1)
	}
	for _, id := range ids {
		e := d.ids[key("work", "mangaupdates", id)]
		assert.Nil(t, e.RetiredAt, id)
		assert.LessOrEqual(t, e.GoneCount, 1, id)
	}
}

// Gone answers are also capped at a tenth of the tries (from 20 on), even
// when they are not in a row: the one past it stops the run unmarked.
func TestListedSyncBreakerCapsGoneAnswersAtATenth(t *testing.T) {
	var ids []string
	for i := 0; i < 40; i++ {
		ids = append(ids, fmt.Sprintf("%02d", i))
	}
	s, src, d := newListed(t, quietLog(), ids...)
	for i := 0; i < 40; i += 4 { // every fourth: never five in a row
		src.fail[ids[i]] = ErrGone
	}
	_, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}})
	require.ErrorIs(t, err, ErrStopRun)
	assert.Equal(t, 1, d.ids[key("work", "mangaupdates", "16")].GoneCount)
	assert.Equal(t, 0, d.ids[key("work", "mangaupdates", "20")].GoneCount, "the sixth gone answer in 21 tries stops the run before it is marked")
	for _, e := range d.ids {
		assert.Nil(t, e.RetiredAt)
	}
}

// A series MangaUpdates merged into another answers as that id: the
// crosswalk row moves to it (Info) and the answer is synced. When the new
// id has a row already, the old row is retired as its duplicate; when the
// old id has no row (--ids), there is nothing to move. None is a failure.
func TestListedSyncMovesAMergedSeries(t *testing.T) {
	var logs bytes.Buffer
	s, src, d := newListed(t, logger.New(logger.LevelInfo, &logs), "1", "3")
	mergedInto := func(from, to string) error {
		return &MovedError{From: Ref{Kind: taxonomy.MediaWork, Source: taxonomy.SourceMangaUpdate, SourceID: from}, Fetched: Fetched{Record: muRecord(to)}}
	}
	src.fail["1"] = mergedInto("1", "9")
	sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}})
	require.NoError(t, err)
	assert.Equal(t, 0, sum.Failed)
	_, old := d.ids[key("work", "mangaupdates", "1")]
	assert.False(t, old)
	assert.Equal(t, "w0", d.ids[key("work", "mangaupdates", "9")].MediaID)
	assert.Contains(t, logs.String(), "INFO [ScraperCommandModule] Moved mangaupdates:work:1 to mangaupdates:work:9 on work w0")

	// "3" merged into "9" too, and "9" has its row: "3" is retired.
	delete(src.fail, "1")
	src.fail["3"] = mergedInto("3", "9")
	sum, err = s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}, IDs: []string{"3"}})
	require.NoError(t, err)
	assert.Equal(t, 0, sum.Failed)
	assert.NotNil(t, d.ids[key("work", "mangaupdates", "3")].RetiredAt)
	assert.Equal(t, "w1", d.ids[key("work", "mangaupdates", "3")].MediaID, "kept as a marker")
	assert.Contains(t, logs.String(), "INFO [ScraperCommandModule] Retired mangaupdates:work:3 on work w1: the source merged it into mangaupdates:work:9, which has a row already")

	// --ids names "7", which we never linked: nothing to move.
	src.fail["7"] = mergedInto("7", "9")
	sum, err = s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}, IDs: []string{"7"}})
	require.NoError(t, err)
	assert.Equal(t, 0, sum.Failed)
	assert.Contains(t, logs.String(), "mangaupdates:work:7 answers as mangaupdates:work:9 (merged); no row of ours to move")
	assert.NotContains(t, logs.String(), "WARN")
}

// A source that reads a record but cannot map it fails that record alone.
type unmappableSource struct{ matchOnlySource }

func (s *unmappableSource) DiscoverRecords(_ context.Context, _ DiscoverQuery, fn func(Fetched) error) error {
	for _, id := range []string{"1", "2", "3"} {
		f := Fetched{Record: s.records[id]}
		if id == "2" {
			f = Fetched{Record: &Record{Ref: Ref{Kind: taxonomy.MediaWork, Source: taxonomy.SourceMangaDex, SourceID: id}}, Err: errors.New("mangadex: decoding manga: bad title")}
		}
		if err := fn(f); err != nil {
			return err
		}
	}
	return nil
}

func TestSyncCountsAnUnmappableRecordFailedAndCarriesOn(t *testing.T) {
	src := &unmappableSource{matchOnlySource{fakeSource{records: map[string]*Record{
		"1": mangaDexRecord("1", "13", ""), "3": mangaDexRecord("3", "14", ""),
	}}}}
	var logs bytes.Buffer
	s, _, m := newSyncer(src, logger.New(logger.LevelInfo, &logs))
	m.malIDs[13], m.malIDs[14] = "w1", "w2"
	m.rows["w1"], m.rows["w2"] = Values{}, Values{}
	p := &recordingProgress{}
	s.Progress = p
	sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork, UpdatedSince: &now}})
	require.NoError(t, err)
	assert.Equal(t, Summary{Seen: 3, Matched: 2, Failed: 1}, sum)
	assert.Contains(t, logs.String(), "WARN [ScraperCommandModule] Could not map mangadex:work:2: mangadex: decoding manga: bad title")
	assert.Equal(t, []string{"1", "3"}, p.begun, "no item for a record not known to be ours")
}

// A crosswalk conflict found while matching is logged inside the title's
// item: the Warn carries its id and marks it partial.
func TestMatchOnlyConflictLandsInTheItem(t *testing.T) {
	src := &matchOnlySource{fakeSource{records: map[string]*Record{"1": mangaDexRecord("1", "13", "22222222222")}}}
	var logs bytes.Buffer
	log := logger.New(logger.LevelInfo, &logs)
	s, d, m := newSyncer(src, log)
	m.malIDs[13] = "w1"
	m.rows["w1"] = Values{}
	_, err := d.LinkExternalID(context.Background(), &external_id.ExternalID{MediaKind: "work", Source: "mangaupdates", SourceID: "11111111111", MediaID: "w1", MatchedBy: "crossref"})
	require.NoError(t, err)

	sink := &eventSink{}
	tracker := progress.NewTracker("run", sink, 1, logger.TrackerLog(log), nil)
	s.Progress = trackerProgress{tracker}
	_, err = s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}})
	require.NoError(t, err)

	assert.Contains(t, logs.String(), "WARN [ScraperCommandModule] [item:mangadex:1] Crossref conflict")
	var outcome string
	for _, e := range sink.events {
		if f, ok := e.(*progress.ItemFinished); ok {
			outcome = f.Outcome
		}
	}
	assert.Equal(t, "partial", outcome)
}

// trackerProgress is the commands package's syncProgress, for these tests.
type trackerProgress struct{ t *progress.Tracker }

func (p trackerProgress) Begin(ctx context.Context, rec *Record) (context.Context, func(error)) {
	q := p.t.Enqueue(ctx, progress.Data{"type": rec.Ref.Source, "id": rec.Ref.SourceID, "url": rec.URL, "title": rec.Title()})
	tctx, scope := p.t.Start(ctx, q, 1)
	return tctx, func(err error) {
		if err != nil {
			p.t.Fail(q, err, false)
			return
		}
		p.t.Finish(q, scope)
	}
}

type eventSink struct{ events []progress.Event }

func (s *eventSink) Publish(e progress.Event) { s.events = append(s.events, e) }
func (s *eventSink) Flush()                   {}

// With --ids the limit stops the fetching, not only the syncing.
func TestListedSyncIDsStopFetchingAtTheLimit(t *testing.T) {
	s, src, _ := newListed(t, quietLog(), "1", "2", "3")
	sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork, Limit: 1}, IDs: []string{"1", "2", "3"}})
	require.NoError(t, err)
	assert.Equal(t, 1, sum.Seen)
	assert.Equal(t, []string{"1"}, src.asked)
}
