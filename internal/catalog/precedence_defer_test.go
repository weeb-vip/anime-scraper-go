package catalog

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/field_precedence"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/source_record"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// openStore is a field_precedence store that notes reads made while a
// title's transaction is open.
type openStore struct {
	fakePrecedenceStore
	open *bool
	inTx int
}

func (s *openStore) All(ctx context.Context) ([]field_precedence.FieldPrecedence, error) {
	if *s.open {
		s.inTx++
	}
	return s.fakePrecedenceStore.All(ctx)
}

func matchOnlySyncer(t *testing.T, store PrecedenceStore, open *bool) (*Syncer, *fakeMedia) {
	t.Helper()
	src := &matchOnlySource{fakeSource{records: map[string]*Record{
		"ours":    mangaDexRecord("ours", "13", ""),
		"notours": mangaDexRecord("notours", "999", ""),
	}}}
	s, d, m := newSyncer(src, quietLog())
	m.malIDs[13] = "w1"
	m.rows["w1"] = Values{FieldStatus: "Finished"}
	s.Tx = func(ctx context.Context, fn func(Repos) error) error {
		*open = true
		defer func() { *open = false }()
		return fn(Repos{Data: d, Media: m})
	}
	c := NewPrecedenceCache(store, quietLog())
	c.Sleep = func(context.Context, time.Duration) error { return nil }
	s.Merger.Precedence = c
	return s, m
}

// A record that is not ours never reads the lists, and an unreadable
// field_precedence never fails or touches it; only the title that needs a
// merge fails.
func TestPrecedenceFailureNeverTouchesARecordNotOurs(t *testing.T) {
	open := false
	store := &openStore{fakePrecedenceStore: fakePrecedenceStore{err: errors.New("relation \"field_precedence\" does not exist")}, open: &open}
	s, _ := matchOnlySyncer(t, store, &open)

	sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}, IDs: []string{"notours"}})
	require.NoError(t, err)
	assert.Equal(t, Summary{Seen: 1, Unmatched: 1}, sum)
	assert.Zero(t, store.reads, "not ours: the lists are never read")

	sum, err = s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}, IDs: []string{"ours"}})
	require.NoError(t, err)
	assert.Equal(t, Summary{Seen: 1, Failed: 1}, sum, "ours, and no lists to merge by")
	assert.NotZero(t, store.reads)
	assert.Zero(t, store.inTx, "never inside the transaction")
}

// The lists are read once the title is known to need a merge, outside its
// transaction, and the merge then goes through.
func TestPrecedenceReadOnlyForATitleThatNeedsAMerge(t *testing.T) {
	open := false
	store := &openStore{fakePrecedenceStore: fakePrecedenceStore{rows: []field_precedence.FieldPrecedence{row("work", "status", "mangadex")}}, open: &open}
	s, _ := matchOnlySyncer(t, store, &open)

	sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}, IDs: []string{"notours", "ours"}})
	require.NoError(t, err)
	assert.Equal(t, 1, sum.Matched)
	assert.Equal(t, 1, sum.Unmatched)
	assert.Zero(t, sum.Failed)
	assert.Equal(t, 1, store.reads, "once, for the title that is ours")
	assert.Zero(t, store.inTx)
}

// After a failed first read (and its one retry), later titles fail at once
// until the backoff has passed, without reading or sleeping again.
func TestPrecedenceFailedFirstReadFailsFastUntilTheBackoff(t *testing.T) {
	clock := now
	store := &fakePrecedenceStore{err: errors.New("timeout")}
	c := NewPrecedenceCache(store, quietLog())
	c.Now = func() time.Time { return clock }
	slept := 0
	c.Sleep = func(context.Context, time.Duration) error { slept++; return nil }

	_, err := c.Get(context.Background())
	require.Error(t, err)
	assert.Equal(t, 2, store.reads)
	_, err = c.Get(context.Background())
	require.ErrorContains(t, err, "timeout")
	assert.Equal(t, 2, store.reads, "no read before the backoff")
	assert.Equal(t, 1, slept, "and no wait")

	clock = clock.Add(PrecedenceRetryBackoff)
	store.err = nil
	_, err = c.Get(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 3, store.reads)
}

// The shared first read waits out its backoff on a context of its own: the
// caller that happened to start it being cancelled does not cut it short for
// everyone else.
func TestPrecedenceFirstReadBackoffOutlivesTheLeader(t *testing.T) {
	store := &fakePrecedenceStore{err: errors.New("timeout")}
	c := NewPrecedenceCache(store, quietLog())
	var sleepErr error = errors.New("not slept")
	c.Sleep = func(ctx context.Context, d time.Duration) error {
		sleepErr = ctx.Err()
		_, has := ctx.Deadline()
		assert.True(t, has, "bounded")
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = c.Get(ctx)
	assert.NoError(t, sleepErr)
	assert.Equal(t, 2, store.reads, "retried after the backoff")
}

// An outage of field_precedence is warned about once, however many refreshes
// fail, and again only after a read has succeeded in between.
func TestPrecedenceRefreshFailuresWarnOncePerOutage(t *testing.T) {
	clock := now
	store := &fakePrecedenceStore{rows: []field_precedence.FieldPrecedence{row("anime", "synopsis", "myanimelist")}}
	var logs bytes.Buffer
	c := NewPrecedenceCache(store, logger.New(logger.LevelDebug, &logs))
	c.Now = func() time.Time { return clock }
	get := func() {
		_, err := c.Get(context.Background())
		require.NoError(t, err)
		clock = clock.Add(PrecedenceTTL + PrecedenceRetryBackoff)
	}
	get()
	store.err = errors.New("connection refused")
	get()
	get()
	get()
	assert.Equal(t, 4, store.reads)
	assert.Equal(t, 1, bytes.Count(logs.Bytes(), []byte("field_precedence unreadable")))
	store.err = nil
	get()
	store.err = errors.New("connection refused")
	get()
	assert.Equal(t, 2, bytes.Count(logs.Bytes(), []byte("field_precedence unreadable")))
}

// Main's rule, kept: a source with a stored record is live even when that
// record cannot be read, so the row's value from it keeps standing.
func TestMergeUnreadableRecordStillLive(t *testing.T) {
	mg, d, m, _ := newMerger()
	m.rows["a2"] = Values{FieldImage: Image{URL: "https://s4.anilist.co/big.jpg"}}
	d.prov[key("anime", "a2", "image_url")] = provRow("a2", "image_url", "anilist")
	d.ids[key("anime", "anilist", "2")] = external_id.ExternalID{MediaKind: "anime", Source: "anilist", SourceID: "2", MediaID: "a2"}
	d.records[key("anime", "anilist", "2")] = source_record.SourceRecord{MediaKind: "anime", Source: "anilist", SourceID: "2", Record: "{not json", FetchedAt: now}
	rec := &Record{Ref: Ref{Kind: taxonomy.MediaAnime, Source: taxonomy.SourceKitsu, SourceID: "k"}, ImageURL: ptr("https://kitsu/small.jpg"), ImageWidth: ptr(100)}
	plan := mergeAndApply(t, mg, "a2", rec, false)
	assert.NotContains(t, changed(plan), "image_url")
}
