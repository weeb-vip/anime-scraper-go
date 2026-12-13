package catalog

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// fakeTx hands fn the fakes as its Repos and counts transactions; beginErr
// fails the BEGIN (fn never runs), commitErr the commit after fn succeeded.
type fakeTx struct {
	repos     Repos
	begun     int
	beginErr  error
	commitErr error
}

func (f *fakeTx) run(ctx context.Context, fn func(Repos) error) error {
	f.begun++
	if f.beginErr != nil {
		return f.beginErr
	}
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

// A match-only source (MangaUpdates): a synced title is one transaction
// and its touch comes after it; a "gone" answer's count and retirement are
// one; a title whose sync failed is rolled back and still touched.
func TestMatchOnlySyncTransactions(t *testing.T) {
	s, src, d := newListed(t, quietLog(), "1", "2", "3")
	tx := &fakeTx{repos: Repos{Data: d, Media: s.Matcher.Media}}
	s.Tx = tx.run
	opts := SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}}

	sum, err := s.Run(context.Background(), opts)
	require.NoError(t, err)
	assert.Equal(t, 3, sum.Matched)
	assert.Equal(t, 3, tx.begun, "one per title")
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
	assert.Equal(t, Summary{Seen: 1, Failed: 1}, sum, "nothing counted for a title rolled back")
	assert.Equal(t, 1, tx.begun)
	assert.Equal(t, []string{"1"}, d.touched)
}

// touchFails is catalog data whose checked_at writes fail.
type touchFails struct{ *fakeData }

func (touchFails) TouchExternalID(context.Context, string, string, string, bool) error {
	return errors.New("checked_at refused")
}

// The touch comes after the title's transaction: its failure is a Warn and
// never undoes the merge.
func TestMatchOnlyTouchFailureKeepsTheMerge(t *testing.T) {
	var logs bytes.Buffer
	s, src, d := newListed(t, logger.New(logger.LevelInfo, &logs), "1")
	data := touchFails{d}
	s.Store = &Store{Data: data}
	s.Matcher.Data, s.Merger.Data = data, data
	s.Tx = (&fakeTx{repos: Repos{Data: data, Media: s.Matcher.Media}}).run
	src.records["1"].Volumes = ptr(12)

	sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}, IDs: []string{"1"}})
	require.NoError(t, err)
	assert.Equal(t, Summary{Seen: 1, Matched: 1, Changed: 1}, sum)
	assert.Contains(t, logs.String(), "Synced mangaupdates:work:1")
	assert.Contains(t, logs.String(), "WARN [ScraperCommandModule] Could not record the attempt at mangaupdates:work:1: checked_at refused")
	assert.NotContains(t, logs.String(), "Could not sync")
	assert.NotEmpty(t, d.records, "source_record kept")
}

// Lines written inside a title's transaction wait for it: on a commit they
// are written; on a rollback only its Warns are, after one saying it was
// rolled back, and its counts never reach the summary.
func TestTitleLogsWaitForTheCommit(t *testing.T) {
	newConflicted := func(logs *bytes.Buffer) (*Syncer, *fakeTx) {
		d, m := newFakeData(), newFakeMedia()
		m.rows["a1"], m.rows["b1"] = Values{}, Values{}
		m.malIDs[5] = "b1"
		_, err := d.LinkExternalID(context.Background(), &external_id.ExternalID{MediaKind: "anime", Source: "anilist", SourceID: "1", MediaID: "a1"})
		require.NoError(t, err)
		rec := animeRecord("1", "5")
		rec.Synopsis = ptr("S")
		p := NewPipeline(d, m, nil, logger.New(logger.LevelDebug, logs))
		tx := &fakeTx{repos: Repos{Data: d, Media: m}}
		p.Tx = tx.run
		return p.Syncer(&fakeSource{records: map[string]*Record{"1": rec}}), tx
	}
	opts := SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaAnime}, IDs: []string{"1"}}

	var logs bytes.Buffer
	s, tx := newConflicted(&logs)
	tx.commitErr = errors.New("commit failed")
	sum, err := s.Run(context.Background(), opts)
	require.NoError(t, err)
	assert.Equal(t, Summary{Seen: 1, Failed: 1}, sum, "not Matched/Changed: rolled back")
	out := logs.String()
	assert.NotContains(t, out, "Synced")
	assert.NotContains(t, out, "DEBUG", "the rolled-back title's Debug lines are dropped")
	rolled := bytes.Index(logs.Bytes(), []byte("WARN [ScraperCommandModule] Rolled back anilist:anime:1: none of its writes were kept"))
	conflict := bytes.Index(logs.Bytes(), []byte("WARN [ScraperCommandModule] Crossref conflict"))
	failed := bytes.Index(logs.Bytes(), []byte("Could not sync anilist:anime:1: commit failed"))
	require.True(t, rolled >= 0 && conflict >= 0 && failed >= 0, out)
	assert.Less(t, rolled, conflict)
	assert.Less(t, conflict, failed)

	logs.Reset()
	s, _ = newConflicted(&logs)
	sum, err = s.Run(context.Background(), opts)
	require.NoError(t, err)
	assert.Equal(t, Summary{Seen: 1, Matched: 1, Changed: 1}, sum)
	out = logs.String()
	assert.NotContains(t, out, "Rolled back")
	assert.Less(t, bytes.Index(logs.Bytes(), []byte("Crossref conflict")), bytes.Index(logs.Bytes(), []byte("Synced anilist:anime:1")))
}

// A gone answer whose transaction itself fails (BEGIN or COMMIT) says so,
// not that one of its statements did.
func TestGoneTransactionFailureIsNamed(t *testing.T) {
	var logs bytes.Buffer
	s, src, d := newListed(t, logger.New(logger.LevelInfo, &logs), "1")
	s.Tx = (&fakeTx{repos: Repos{Data: d, Media: s.Matcher.Media}, beginErr: errors.New("connection reset")}).run
	src.fail["1"] = ErrGone

	sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}, IDs: []string{"1"}})
	require.NoError(t, err)
	assert.Equal(t, 1, sum.Failed)
	assert.Contains(t, logs.String(), "Could not record that mangaupdates:work:1 is gone at the source: its transaction failed, nothing was recorded: connection reset")
	assert.Zero(t, d.ids[key("work", "mangaupdates", "1")].GoneCount)
}
