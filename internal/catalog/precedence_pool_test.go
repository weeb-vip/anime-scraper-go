package catalog

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/field_precedence"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// pool is a connection pool of n: a transaction holds a connection until it
// ends, and so does a read of field_precedence. A read that finds none
// within wait fails, where the real pool would block forever.
type pool struct {
	conns chan struct{}
	wait  time.Duration
}

func newPool(n int) *pool {
	p := &pool{conns: make(chan struct{}, n), wait: 2 * time.Second}
	for i := 0; i < n; i++ {
		p.conns <- struct{}{}
	}
	return p
}

var errPoolExhausted = errors.New("pool exhausted: every connection is held by a title's transaction")

func (p *pool) acquire() error {
	select {
	case <-p.conns:
		return nil
	case <-time.After(p.wait):
		return errPoolExhausted
	}
}

func (p *pool) release() { p.conns <- struct{}{} }

// pooledStore reads field_precedence over a connection from the pool.
type pooledStore struct {
	pool *pool
	mu   sync.Mutex
	rows []field_precedence.FieldPrecedence
	n    int
	// starved counts reads begun while every connection was held: inside a
	// title's transaction, a read that waits on the others to finish (and,
	// with the cache held meanwhile, forever).
	starved int
}

func (s *pooledStore) All(context.Context) ([]field_precedence.FieldPrecedence, error) {
	s.mu.Lock()
	if len(s.pool.conns) == 0 {
		s.starved++
	}
	s.mu.Unlock()
	if err := s.pool.acquire(); err != nil {
		return nil, err
	}
	defer s.pool.release()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.n++
	return s.rows, nil
}

// N workers each inside a title's transaction (holding every connection)
// when the lists expire: the merge must not need another connection to
// read them.
func TestPrecedenceIsNeverReadInsideATitleTransaction(t *testing.T) {
	const n = 3
	p := newPool(n)
	store := &pooledStore{pool: p, rows: []field_precedence.FieldPrecedence{row("anime", "synopsis", "myanimelist", "anilist")}}
	var mu sync.Mutex
	clock := now
	cache := NewPrecedenceCache(store, quietLog())
	cache.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	_, err := cache.Get(context.Background())
	require.NoError(t, err)

	inTx := sync.WaitGroup{}
	inTx.Add(n)
	expired := make(chan struct{})
	errs := make([]error, n)
	var done sync.WaitGroup
	for i := 0; i < n; i++ {
		d, m := newFakeData(), newFakeMedia()
		m.rows["a1"] = Values{FieldSynopsis: "MAL synopsis"}
		sm := NewScrapeMerge(d, m, quietLog())
		sm.Merger.Precedence = cache
		sm.Tx = func(ctx context.Context, fn func(Repos) error) error {
			if err := p.acquire(); err != nil {
				return err
			}
			defer p.release()
			inTx.Done()
			<-expired // every worker is in its transaction when the TTL runs out
			return fn(Repos{Data: d, Media: m})
		}
		done.Add(1)
		go func(i int) {
			defer done.Done()
			_, errs[i] = sm.SetField(context.Background(), taxonomy.MediaAnime, "a1", taxonomy.SourceAniList, FieldSynopsis, "AniList synopsis")
		}(i)
	}
	inTx.Wait()
	mu.Lock()
	clock = clock.Add(PrecedenceTTL + time.Second)
	mu.Unlock()
	close(expired)
	done.Wait()
	for _, err := range errs {
		assert.NoError(t, err)
	}
	assert.Zero(t, store.starved, "no read while the transactions held the pool")
	assert.Equal(t, 1, store.n, "the lists were taken before the transactions")
}

// A refresh does not hold the cache while it reads: other titles keep
// merging by the lists they had.
func TestPrecedenceRefreshServesTheOldListsMeanwhile(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	store := &blockingStore{rows: []field_precedence.FieldPrecedence{row("anime", "synopsis", "myanimelist")}}
	clock := now
	c := NewPrecedenceCache(store, quietLog())
	c.Now = func() time.Time { return clock }
	_, err := c.Get(context.Background())
	require.NoError(t, err)

	store.block, store.started = release, started
	store.rows = []field_precedence.FieldPrecedence{row("anime", "synopsis", "anilist")}
	clock = clock.Add(PrecedenceTTL)
	go func() { _, _ = c.Get(context.Background()) }()
	<-started
	got := make(chan Precedences, 1)
	go func() { p, _ := c.Get(context.Background()); got <- p }()
	select {
	case p := <-got:
		assert.Equal(t, []string{"myanimelist"}, p.For(taxonomy.MediaAnime, FieldSynopsis), "the old lists while one refresh reads")
	case <-time.After(2 * time.Second):
		t.Fatal("Get waited on another caller's refresh")
	}
	close(release)
}

type blockingStore struct {
	mu      sync.Mutex
	rows    []field_precedence.FieldPrecedence
	block   chan struct{}
	started chan struct{}
}

func (s *blockingStore) All(context.Context) ([]field_precedence.FieldPrecedence, error) {
	if s.block != nil {
		s.started <- struct{}{}
		<-s.block
	}
	return s.rows, nil
}

// Never read: the title fails with a clear error rather than merging by
// the compiled defaults, after one retry; the next title tries again.
func TestPrecedenceNeverReadFailsTheTitle(t *testing.T) {
	store := &fakePrecedenceStore{err: errors.New("relation \"field_precedence\" does not exist")}
	var logs bytes.Buffer
	c := NewPrecedenceCache(store, logger.New(logger.LevelDebug, &logs))
	clock := now
	c.Now = func() time.Time { return clock }
	var slept []time.Duration
	c.Sleep = func(ctx context.Context, d time.Duration) error { slept = append(slept, d); return nil }

	d, m := newFakeData(), newFakeMedia()
	m.rows["a1"] = Values{FieldSynopsis: "MAL synopsis"}
	sm := NewScrapeMerge(d, m, quietLog())
	sm.Merger.Precedence = c
	_, err := sm.SetField(context.Background(), taxonomy.MediaAnime, "a1", taxonomy.SourceAniList, FieldSynopsis, "AniList synopsis")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "field precedence")
	assert.Contains(t, err.Error(), "does not exist")
	assert.Equal(t, "MAL synopsis", m.rows["a1"][FieldSynopsis], "nothing merged by the defaults")
	assert.Equal(t, 2, store.reads, "one retry")
	assert.Equal(t, []time.Duration{PrecedenceRetryBackoff}, slept)

	clock = clock.Add(PrecedenceRetryBackoff) // a later title, after the backoff
	store.err = nil
	store.rows = []field_precedence.FieldPrecedence{row("anime", "synopsis", "anilist")}
	_, err = sm.SetField(context.Background(), taxonomy.MediaAnime, "a1", taxonomy.SourceAniList, FieldSynopsis, "AniList synopsis")
	require.NoError(t, err)
	assert.Equal(t, "AniList synopsis", m.rows["a1"][FieldSynopsis])
}

// A failed refresh keeps the lists, is not counted as a read, and is
// retried after the backoff rather than on every title.
func TestPrecedenceFailedRefreshRetriesAfterTheBackoff(t *testing.T) {
	clock := now
	store := &fakePrecedenceStore{rows: []field_precedence.FieldPrecedence{row("anime", "synopsis", "myanimelist")}}
	c := NewPrecedenceCache(store, quietLog())
	c.Now = func() time.Time { return clock }
	ctx := context.Background()
	_, err := c.Get(ctx)
	require.NoError(t, err)

	store.err = errors.New("timeout")
	clock = clock.Add(PrecedenceTTL)
	p, err := c.Get(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"myanimelist"}, p.For(taxonomy.MediaAnime, FieldSynopsis))
	_, _ = c.Get(ctx)
	assert.Equal(t, 2, store.reads, "not again before the backoff")
	clock = clock.Add(PrecedenceRetryBackoff)
	store.err = nil
	_, _ = c.Get(ctx)
	assert.Equal(t, 3, store.reads, "the failure did not count as loaded")
}

// The read outlives a cancelled caller: one title's cancellation does not
// fail the shared read.
func TestPrecedenceReadIgnoresTheCallersCancellation(t *testing.T) {
	store := &ctxStore{}
	c := NewPrecedenceCache(store, quietLog())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.Get(ctx)
	require.NoError(t, err)
	assert.NoError(t, store.seen, "read with a live context")
	_, hasDeadline := store.deadline()
	assert.True(t, hasDeadline, "and a timeout")
}

type ctxStore struct {
	seen error
	dl   *time.Time
}

func (s *ctxStore) All(ctx context.Context) ([]field_precedence.FieldPrecedence, error) {
	s.seen = ctx.Err()
	if d, ok := ctx.Deadline(); ok {
		s.dl = &d
	}
	return nil, nil
}

func (s *ctxStore) deadline() (time.Time, bool) {
	if s.dl == nil {
		return time.Time{}, false
	}
	return *s.dl, true
}

// A problem is warned about again once a read without it has come between.
func TestPrecedenceWarnsAgainAfterAProblemCameBack(t *testing.T) {
	clock := now
	bad := []field_precedence.FieldPrecedence{row("anime", "synopsis", "bogus", "anilist")}
	store := &fakePrecedenceStore{rows: bad}
	var logs bytes.Buffer
	c := NewPrecedenceCache(store, logger.New(logger.LevelDebug, &logs))
	c.Now = func() time.Time { return clock }
	for _, rows := range [][]field_precedence.FieldPrecedence{bad, bad, nil, bad} {
		store.rows = rows
		_, err := c.Get(context.Background())
		require.NoError(t, err)
		clock = clock.Add(PrecedenceTTL)
	}
	assert.Equal(t, 2, bytes.Count(logs.Bytes(), []byte(`unknown source "bogus"`)))
}

// txWatch is a PrecedenceSource that notes whether a transaction was open
// when the lists were asked for.
type txWatch struct {
	open    *bool
	gets    int
	inTxGet int
}

func (w *txWatch) Get(context.Context) (Precedences, error) {
	w.gets++
	if *w.open {
		w.inTxGet++
	}
	return DefaultPrecedences(), nil
}

func TestSyncReadsPrecedenceBeforeEachTitleTransaction(t *testing.T) {
	src := &fakeSource{records: map[string]*Record{"1": animeRecord("1", ""), "2": animeRecord("2", "")}}
	d, m := newFakeData(), newFakeMedia()
	p := NewPipeline(d, m, &fakeTagger{}, quietLog())
	open := false
	p.Tx = func(ctx context.Context, fn func(Repos) error) error {
		open = true
		defer func() { open = false }()
		return fn(Repos{Data: d, Media: m})
	}
	w := &txWatch{open: &open}
	p.Merger.Precedence = w
	_, err := p.Syncer(src).Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaAnime}})
	require.NoError(t, err)
	assert.Equal(t, 2, w.gets, "once per title")
	assert.Zero(t, w.inTxGet)
}
