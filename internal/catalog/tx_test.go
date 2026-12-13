package catalog

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// fakeTx hands fn the fakes as its Repos and counts transactions; commitErr
// fails the commit after fn succeeded.
type fakeTx struct {
	repos     Repos
	begun     int
	commitErr error
}

func (f *fakeTx) run(ctx context.Context, fn func(Repos) error) error {
	f.begun++
	if err := fn(f.repos); err != nil {
		return err
	}
	return f.commitErr
}

func TestSyncRunsEachTitleInOneTransaction(t *testing.T) {
	rec := animeRecord("1", "")
	rec.Tags = []taxonomy.SourceTag{{Key: "genre:action", Name: "Action"}}
	src := &fakeSource{records: map[string]*Record{"1": rec, "2": animeRecord("2", "")}}
	d, m := newFakeData(), newFakeMedia()
	own, inTx := &fakeTagger{}, &fakeTagger{}
	p := NewPipeline(d, m, own, quietLog())
	tx := &fakeTx{repos: Repos{Data: d, Media: m, Tagger: inTx}}
	p.Tx = tx.run
	s := p.Syncer(src)

	sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaAnime}})
	require.NoError(t, err)
	assert.Equal(t, Summary{Seen: 2, Created: 2}, sum)
	assert.Equal(t, 2, tx.begun, "one transaction per title")
	assert.Len(t, inTx.calls, 2, "tags go through the transaction's tagger")
	assert.Empty(t, own.calls)

	// An unchanged title is checked in its transaction too.
	sum, err = s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaAnime}})
	require.NoError(t, err)
	assert.Equal(t, Summary{Seen: 2, Unchanged: 2}, sum)
	assert.Equal(t, 4, tx.begun)

	// A dry run writes nothing, so opens none.
	_, err = s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaAnime}, DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, 4, tx.begun)
}

func TestSyncReportsAFailedCommitAsTheTitlesFailure(t *testing.T) {
	src := &fakeSource{records: map[string]*Record{"1": animeRecord("1", "")}}
	d, m := newFakeData(), newFakeMedia()
	var logs bytes.Buffer
	p := NewPipeline(d, m, nil, logger.New(logger.LevelDebug, &logs))
	tx := &fakeTx{repos: Repos{Data: d, Media: m}, commitErr: errors.New("could not serialize")}
	p.Tx = tx.run
	s := p.Syncer(src)
	prog := &recordingProgress{}
	s.Progress = prog

	sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaAnime}})
	require.NoError(t, err)
	assert.Equal(t, 1, sum.Failed)
	require.Error(t, prog.ended["1"])
	assert.Contains(t, prog.ended["1"].Error(), "could not serialize")
	assert.NotContains(t, logs.String(), "Synced", "logged only once committed")
	assert.Contains(t, logs.String(), "Could not sync anilist:anime:1: could not serialize")
}

func TestScrapeMergeRunsInOneTransaction(t *testing.T) {
	d, m := newFakeData(), newFakeMedia()
	m.rows["a1"] = Values{}
	var logs bytes.Buffer
	sm := NewScrapeMerge(d, m, logger.New(logger.LevelDebug, &logs))
	tx := &fakeTx{repos: Repos{Data: d, Media: m}}
	sm.Tx = tx.run
	rec := &Record{Ref: Ref{Kind: taxonomy.MediaAnime, Source: taxonomy.SourceMyAnimeList, SourceID: "5114"}}

	plan, err := sm.Merge(context.Background(), "a1", rec, Values{FieldSynopsis: "S", FieldEpisodes: 64}, true)
	require.NoError(t, err)
	assert.Len(t, plan.Changes, 2)
	assert.Equal(t, 1, tx.begun)
	assert.Equal(t, "myanimelist", d.provSource(taxonomy.MediaAnime, "a1", "synopsis"))
	assert.Contains(t, logs.String(), "Merged anime a1.synopsis from myanimelist")

	_, err = sm.SetField(context.Background(), taxonomy.MediaAnime, "a1", taxonomy.SourceMyAnimeList, FieldSourceWork, "w1")
	require.NoError(t, err)
	assert.Equal(t, 2, tx.begun)

	// A failed commit is the merge's error, and nothing is logged as merged.
	logs.Reset()
	tx.commitErr = errors.New("commit failed")
	_, err = sm.Merge(context.Background(), "a1", rec, Values{FieldSynopsis: "T"}, false)
	require.ErrorContains(t, err, "commit failed")
	assert.NotContains(t, logs.String(), "Merged")
}

// A match-only source (MangaUpdates): a synced title and its touch are one
// transaction; a "gone" answer's count and retirement are one; a title
// whose sync failed is rolled back and touched on its own.
func TestMatchOnlySyncTransactions(t *testing.T) {
	s, src, d := newListed(t, quietLog(), "1", "2", "3")
	tx := &fakeTx{repos: Repos{Data: d, Media: s.Matcher.Media}}
	s.Tx = tx.run
	opts := SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}}

	sum, err := s.Run(context.Background(), opts)
	require.NoError(t, err)
	assert.Equal(t, 3, sum.Matched)
	assert.Equal(t, 3, tx.begun, "one per title, touch included")
	assert.Equal(t, []string{"1", "2", "3"}, d.touched)

	// Gone twice in a row: each answer is one transaction (count, then
	// count and retire).
	src.fail["2"] = ErrGone
	tx.begun, d.touched = 0, nil
	_, err = s.Run(context.Background(), opts)
	require.NoError(t, err)
	_, err = s.Run(context.Background(), opts)
	require.NoError(t, err)
	assert.Equal(t, 4+2, tx.begun)
	assert.NotNil(t, d.ids[key("work", "mangaupdates", "2")].RetiredAt)

	// A failed commit fails the title; the attempt is still recorded.
	delete(src.fail, "2")
	src.records["1"].Synopsis = ptr("changed")
	tx.commitErr = errors.New("commit failed")
	tx.begun, d.touched = 0, nil
	opts.IDs = []string{"1"}
	sum, err = s.Run(context.Background(), opts)
	require.NoError(t, err)
	assert.Equal(t, 1, sum.Failed)
	assert.Equal(t, 1, tx.begun)
	assert.Equal(t, []string{"1", "1"}, d.touched, "in the rolled-back transaction, then on its own")
}
