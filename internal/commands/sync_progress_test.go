package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

type eventSink struct {
	mu     sync.Mutex
	events []progress.Event
}

func (s *eventSink) Publish(e progress.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
}
func (s *eventSink) Flush() {}

func (s *eventSink) decoded(t *testing.T) []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []map[string]any
	for _, e := range s.events {
		raw, err := json.Marshal(e)
		require.NoError(t, err)
		var obj map[string]any
		require.NoError(t, json.Unmarshal(raw, &obj))
		out = append(out, obj)
	}
	return out
}

func aniListRecord(id, title string) *catalog.Record {
	return &catalog.Record{
		Ref:    catalog.Ref{Kind: taxonomy.MediaAnime, Source: taxonomy.SourceAniList, SourceID: id},
		URL:    "https://anilist.co/anime/" + id,
		Titles: []catalog.Title{{Lang: "en", Text: title}},
	}
}

func TestSyncProgressEmitsScrapeEvents(t *testing.T) {
	sink := &eventSink{}
	var logs bytes.Buffer
	log := logger.New(logger.LevelInfo, &logs)
	tracker := newSyncTracker("scrape-anilist-1", sink, log)
	p := syncProgress{tracker: tracker}
	tracker.RunStarted("sync anilist --season WINTER_2027", 1)

	ctx, done := p.Begin(context.Background(), aniListRecord("5114", "Fullmetal Alchemist: Brotherhood"))
	log.Info(ctx, "Synced it")
	done(nil)
	_, done = p.Begin(context.Background(), aniListRecord("21", "One Piece"))
	done(errors.New("merging: connection refused"))
	tracker.RunSummary()

	ev := sink.decoded(t)
	var names []string
	for _, e := range ev {
		names = append(names, e["ev"].(string))
		assert.Equal(t, "scrape-anilist-1", e["run"])
		assert.EqualValues(t, progress.EventVersion, e["v"])
	}
	assert.Equal(t, []string{"run.started", "item.queued", "item.started", "item.finished", "item.queued", "item.started", "item.failed", "run.summary"}, names)

	queued := ev[1]
	assert.Equal(t, "anilist:5114", queued["id"])
	assert.Equal(t, "anilist", queued["kind"])
	assert.Equal(t, "Fullmetal Alchemist: Brotherhood", queued["label"])
	assert.Equal(t, "https://anilist.co/anime/5114", queued["url"])
	assert.EqualValues(t, 1, queued["maxAttempts"])
	assert.Nil(t, queued["parent"])
	assert.Equal(t, map[string]any{"type": "anilist", "url": "https://anilist.co/anime/5114", "id": "5114", "kind": "anime", "title": "Fullmetal Alchemist: Brotherhood"}, queued["data"])

	assert.Equal(t, "ok", ev[3]["outcome"])
	failed := ev[6]
	assert.Equal(t, "anilist:21", failed["id"])
	assert.Equal(t, false, failed["willRetry"])
	assert.Equal(t, "database", failed["errorClass"])

	summary := ev[7]
	assert.EqualValues(t, 2, summary["known"])
	assert.EqualValues(t, 1, summary["ok"])
	assert.EqualValues(t, 1, summary["failed"])

	assert.Contains(t, logs.String(), "[item:anilist:5114] Synced it")
}
