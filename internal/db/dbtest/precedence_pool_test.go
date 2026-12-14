//go:build integration

package dbtest

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/field_precedence"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/services/fieldprecedence"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// A pool of n connections, n workers each inside a title's transaction when
// the precedence lists expire: every merge still finishes. Reading the
// lists inside the transaction would need an (n+1)th connection; with the
// cache locked across that read, the others queue behind it and nothing
// ever frees one.
func TestPrecedenceExpiryWithThePoolFullOfTransactions(t *testing.T) {
	resetCatalog(t)
	const n = 3
	pooled, err := db.NewDatabase(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pooled.Close() })
	sqlDB, err := pooled.DB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(n)

	ids := make([]string, n)
	for i := range ids {
		ids[i] = uuid.NewString()
		require.NoError(t, database.DB.Exec(`INSERT INTO anime (id, title_en) VALUES (?, ?)`, ids[i], "Pool "+ids[i]).Error)
	}

	var mu sync.Mutex
	clock := time.Now()
	cache := catalog.NewPrecedenceCache(
		fieldprecedence.NewFieldPrecedenceService(field_precedence.NewFieldPrecedenceRepository(pooled)),
		logger.New(logger.LevelError, io.Discard))
	cache.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	_, err = cache.Get(ctx())
	require.NoError(t, err)

	inTx := sync.WaitGroup{}
	inTx.Add(n)
	expired := make(chan struct{})
	// The transaction holds its connection (BEGIN and a statement have run)
	// before every worker waits for the lists to expire.
	txOn := catalog.TxOn(pooled, func(tx *db.DB) catalog.Repos {
		if err := tx.DB.Exec(`SELECT 1`).Error; err != nil {
			t.Error(err)
		}
		inTx.Done()
		<-expired
		return catalogReposOn(tx)
	})
	errs := make([]error, n)
	var done sync.WaitGroup
	for i := 0; i < n; i++ {
		direct := catalogReposOn(pooled)
		sm := catalog.NewScrapeMerge(direct.Data, direct.Media, logger.New(logger.LevelError, io.Discard))
		sm.Merger.Precedence = cache
		sm.Tx = txOn
		done.Add(1)
		go func(i int) {
			defer done.Done()
			c, cancel := context.WithTimeout(ctx(), 20*time.Second)
			defer cancel()
			_, errs[i] = sm.SetField(c, taxonomy.MediaAnime, ids[i], taxonomy.SourceAniList, catalog.FieldSynopsis, "AniList synopsis")
		}(i)
	}
	inTx.Wait()
	mu.Lock()
	clock = clock.Add(catalog.PrecedenceTTL + time.Second)
	mu.Unlock()
	close(expired)
	done.Wait()
	for i, err := range errs {
		require.NoError(t, err)
		assert.Equal(t, "AniList synopsis", *rawString(t, `SELECT synopsis FROM anime WHERE id = ?`, ids[i]))
	}
}
