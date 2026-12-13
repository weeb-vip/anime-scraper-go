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

// A series that cannot be fetched moves to the back too; one MangaUpdates
// no longer has is retired (its crosswalk row removed, at Info).
func TestListedSyncRecordsFailuresAndRetiresGoneSeries(t *testing.T) {
	var logs bytes.Buffer
	s, src, d := newListed(t, logger.New(logger.LevelInfo, &logs), "1", "2", "3")
	src.fail["1"] = errors.New("mangaupdates: mapping: no title")
	src.fail["2"] = fmt.Errorf("mangaupdates: series 2: %w", ErrGone)

	opts := SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}}
	_, err := s.Run(context.Background(), opts)
	require.NoError(t, err)

	_, kept := d.ids[key("work", "mangaupdates", "1")]
	assert.True(t, kept, "a failed fetch keeps its row")
	_, kept = d.ids[key("work", "mangaupdates", "2")]
	assert.False(t, kept, "a series the source no longer has is retired")
	assert.Contains(t, logs.String(), "INFO [ScraperCommandModule] Retired mangaupdates:work:2 from work w1")
	assert.NotContains(t, logs.String(), "work:2: ", "a retired series is no warning")
	ids, err := d.SourceIDs(context.Background(), "work", "mangaupdates", 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "3"}, ids, "both tried: the failed one first, it was tried first")

	// Next run with --limit 1: "1" (failed) was tried before "3", so it is
	// still first; once tried again it goes behind "3".
	src.asked = nil
	opts.Query.Limit = 1
	_, err = s.Run(context.Background(), opts)
	require.NoError(t, err)
	_, err = s.Run(context.Background(), opts)
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "3"}, src.asked)
	assert.Contains(t, d.touched, "1")
}
