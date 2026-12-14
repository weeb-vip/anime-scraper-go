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
	p := syncProgress{tracker: tracker, kind: progress.KindAniList}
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

// The manga syncs report the same per-title items, kinds mangadex and
// mangaupdates, keyed on the source's own id (a MangaDex uuid, a decimal
// MangaUpdates id) rather than anything in the URL.
func TestSyncProgressMangaSources(t *testing.T) {
	cases := []struct {
		kind progress.Kind
		rec  *catalog.Record
		id   string
	}{
		{progress.KindMangaDex, &catalog.Record{
			Ref:    catalog.Ref{Kind: taxonomy.MediaWork, Source: "mangadex", SourceID: "801513ba-a712-498c-8f57-cae55b38cc92"},
			URL:    "https://mangadex.org/title/801513ba-a712-498c-8f57-cae55b38cc92",
			Titles: []catalog.Title{{Lang: "en", Text: "Berserk"}},
		}, "mangadex:801513ba-a712-498c-8f57-cae55b38cc92"},
		{progress.KindMangaUpdates, &catalog.Record{
			Ref:    catalog.Ref{Kind: taxonomy.MediaWork, Source: "mangaupdates", SourceID: "55099564912"},
			URL:    "https://www.mangaupdates.com/series/pb8uwds/berserk",
			Titles: []catalog.Title{{Lang: "en", Text: "Berserk"}},
		}, "mangaupdates:55099564912"},
	}
	for _, c := range cases {
		sink := &eventSink{}
		var logs bytes.Buffer
		log := logger.New(logger.LevelInfo, &logs)
		tracker := newSyncTracker("run-1", sink, log)
		p := syncProgress{tracker: tracker, kind: c.kind}
		ctx, done := p.Begin(context.Background(), c.rec)
		log.Info(ctx, "Synced it")
		done(nil)

		ev := sink.decoded(t)
		require.Len(t, ev, 3)
		assert.Equal(t, c.id, ev[0]["id"])
		assert.Equal(t, string(c.kind), ev[0]["kind"])
		assert.Equal(t, "Berserk", ev[0]["label"])
		assert.Equal(t, "ok", ev[2]["outcome"])
		assert.Contains(t, logs.String(), "[item:"+c.id+"] Synced it")
	}
}

// The Syncer's expected count reaches the run as run.expected.
func TestSyncProgressSendsExpected(t *testing.T) {
	sink := &eventSink{}
	tracker := newSyncTracker("scrape-anilist-2", sink, logger.New(logger.LevelInfo, &bytes.Buffer{}))
	var p catalog.TitleProgress = syncProgress{tracker: tracker, kind: progress.KindAniList}
	e, ok := p.(catalog.ExpectProgress)
	require.True(t, ok)
	e.Expect(4870, true)

	ev := sink.decoded(t)
	require.Len(t, ev, 1)
	assert.Equal(t, "run.expected", ev[0]["ev"])
	assert.EqualValues(t, 4870, ev[0]["expected"])
	assert.Equal(t, true, ev[0]["more"])
}
