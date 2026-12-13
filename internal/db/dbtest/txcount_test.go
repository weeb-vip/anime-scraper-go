//go:build integration

package dbtest

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// txCounts is what reached the server through a countingPool: every
// statement outside a transaction is its own (autocommitted) transaction.
type txCounts struct {
	// Autocommit statements, and those of them that write.
	Autocommit, AutocommitWrites int
	// Committed transactions, and those of them that wrote.
	Committed, CommittedWrites int
	RolledBack                 int
}

// Commits is every transaction the server committed.
func (c txCounts) Commits() int { return c.Autocommit + c.Committed }

// WriteCommits is every commit that wrote, so waited on the WAL flush.
func (c txCounts) WriteCommits() int { return c.AutocommitWrites + c.CommittedWrites }

// countingPool is a gorm ConnPool over the test database's *sql.DB that
// counts transactions.
type countingPool struct {
	db *sql.DB
	mu sync.Mutex
	n  txCounts
}

func isWrite(query string) bool {
	q := strings.ToUpper(strings.TrimSpace(query))
	for _, w := range []string{"INSERT", "UPDATE", "DELETE"} {
		if strings.HasPrefix(q, w) {
			return true
		}
	}
	// retag_media and friends write media_tag from a SELECT.
	return strings.Contains(q, "RETAG_")
}

func (p *countingPool) autocommit(query string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.n.Autocommit++
	if isWrite(query) {
		p.n.AutocommitWrites++
	}
}

func (p *countingPool) counts() txCounts {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.n
}

func (p *countingPool) reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.n = txCounts{}
}

func (p *countingPool) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return p.db.PrepareContext(ctx, query)
}

func (p *countingPool) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	p.autocommit(query)
	return p.db.ExecContext(ctx, query, args...)
}

func (p *countingPool) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	p.autocommit(query)
	return p.db.QueryContext(ctx, query, args...)
}

func (p *countingPool) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	p.autocommit(query)
	return p.db.QueryRowContext(ctx, query, args...)
}

func (p *countingPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.db.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &countingTx{Tx: tx, pool: p}, nil
}

func (p *countingPool) GetDBConn() (*sql.DB, error) { return p.db, nil }

type countingTx struct {
	*sql.Tx
	pool   *countingPool
	writes bool
}

func (t *countingTx) note(query string) {
	if isWrite(query) {
		t.writes = true
	}
}

func (t *countingTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	t.note(query)
	return t.Tx.ExecContext(ctx, query, args...)
}

func (t *countingTx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	t.note(query)
	return t.Tx.QueryContext(ctx, query, args...)
}

func (t *countingTx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	t.note(query)
	return t.Tx.QueryRowContext(ctx, query, args...)
}

func (t *countingTx) Commit() error {
	err := t.Tx.Commit()
	t.pool.mu.Lock()
	defer t.pool.mu.Unlock()
	if err == nil {
		t.pool.n.Committed++
		if t.writes {
			t.pool.n.CommittedWrites++
		}
	}
	return err
}

func (t *countingTx) Rollback() error {
	err := t.Tx.Rollback()
	t.pool.mu.Lock()
	defer t.pool.mu.Unlock()
	t.pool.n.RolledBack++
	return err
}

// countTransactions points the package's database at a counting pool over
// the same connections for the rest of the test.
func countTransactions(t *testing.T) *countingPool {
	t.Helper()
	sqlDB, err := database.DB.DB()
	require.NoError(t, err)
	pool := &countingPool{db: sqlDB}
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	require.NoError(t, err)
	saved := database
	database = &db.DB{DB: g}
	t.Cleanup(func() { database = saved })
	pool.reset()
	return pool
}
