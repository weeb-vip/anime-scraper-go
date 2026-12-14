package catalog

import (
	"context"
	"errors"

	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// Repos are what a title's catalog write goes through, all on one
// transaction: the catalog's tables, our anime and work rows, and the
// tagger.
type Repos struct {
	Data  Data
	Media MediaStore
	// Tagger replaces the merger's tagger inside the transaction; nil
	// keeps the merger's own (which then commits on its own).
	Tagger taxonomy.Tagger
}

// Tx runs fn with Repos on one database transaction: committed when fn
// returns nil, rolled back otherwise. Every write of a title's merge (its
// columns, field_provenance, external_id, source_record, source tags and
// the retag) goes through one, so a title costs one commit and a failure
// leaves nothing half-merged.
type Tx func(ctx context.Context, fn func(r Repos) error) error

// TxOn is the Tx over database. on builds the Repos over a transaction's
// handle (the DI root's services, on tx); the tagger's own transaction
// becomes a savepoint in it.
func TxOn(database *db.DB, on func(tx *db.DB) Repos) Tx {
	return func(ctx context.Context, fn func(Repos) error) error {
		return database.Transaction(ctx, func(tx *db.DB) error {
			return fn(on(tx))
		})
	}
}

// inTx runs fn on tx's Repos, or on direct when tx is nil (no transaction:
// tests over fakes, or a caller that has not wired one).
func inTx(ctx context.Context, tx Tx, direct Repos, fn func(r Repos) error) error {
	if tx == nil {
		return fn(direct)
	}
	return tx(ctx, fn)
}

// inTitleTx is inTx for one title's writes. fn gets the txLog its lines
// go through (nil without a Tx: nothing is held back). When the
// transaction commits the lines are written; when it fails only its Warn and
// Error lines are, after one Warn (in warnCtx's context) that the title's
// writes were rolled back.
func inTitleTx(ctx context.Context, tx Tx, direct Repos, log logger.Logger, what string, warnCtx func() context.Context, fn func(r Repos, buf *txLog) error) error {
	if tx == nil {
		return fn(direct, nil)
	}
	buf := &txLog{}
	err := tx(ctx, func(r Repos) error { return fn(r, buf) })
	if errors.Is(err, errNeedPrecedence) {
		return err // rolled back to read the lists; runs again (Merger.withPrecedence)
	}
	if err != nil {
		log.Warn(warnCtx(), "Rolled back %s: none of its writes were kept", what)
		buf.rolledBack()
		return err
	}
	buf.committed()
	return nil
}

// held is log through buf, or log itself without one.
func held(buf *txLog, log logger.Logger) logger.Logger {
	if buf == nil || log == nil {
		return log
	}
	return buf.logger(log)
}

// on is m with its data, rows and tagger on r, logging through buf.
func (m *Merger) on(r Repos, buf *txLog) *Merger {
	c := *m
	c.Data, c.Media = r.Data, r.Media
	if c.Tagger != nil && r.Tagger != nil {
		c.Tagger = r.Tagger
	}
	c.Log = held(buf, m.Log)
	return &c
}
