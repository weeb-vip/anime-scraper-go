package commands

import (
	"context"

	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
)

// syncProgress reports a sync's titles as progress items, the same events a
// scrape sends, so the admin panel's run page follows a sync title by title.
// Each title is queued and started as the sync reaches it: a sync never knows
// its whole list up front either.
type syncProgress struct {
	tracker *progress.Tracker
	// kind is the source's item kind (progress.KindAniList, ...).
	kind progress.Kind
}

// newSyncTracker is a sync's tracker. A title is tried once: a sync that
// fails one carries on, and the next sync picks it up again.
func newSyncTracker(run string, sink progress.Sink, log logger.Logger) *progress.Tracker {
	if run == "" {
		run = "local"
	}
	return progress.NewTracker(run, sink, 1, logger.TrackerLog(log), nil)
}

var (
	_ catalog.TitleProgress  = syncProgress{}
	_ catalog.ExpectProgress = syncProgress{}
)

// Expect sends the run's expected title count (run.expected).
func (p syncProgress) Expect(n int, more bool) { p.tracker.Expect(n, more) }

func (p syncProgress) Begin(ctx context.Context, rec *catalog.Record) (context.Context, func(error)) {
	q := p.tracker.Enqueue(ctx, progress.Data{
		"type":  string(p.kind),
		"url":   rec.URL,
		"id":    rec.Ref.SourceID,
		"kind":  string(rec.Ref.Kind),
		"title": rec.Title(),
	})
	if q == nil {
		return ctx, func(error) {}
	}
	tctx, scope := p.tracker.Start(ctx, q, 1)
	return tctx, func(err error) {
		if err != nil {
			p.tracker.Fail(q, err, false)
			return
		}
		p.tracker.Finish(q, scope)
	}
}
