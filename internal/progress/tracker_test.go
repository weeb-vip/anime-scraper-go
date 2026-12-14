package progress

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type memSink struct {
	mu     sync.Mutex
	events []Event
}

func (m *memSink) Publish(e Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, e)
}
func (m *memSink) Flush() {}

func (m *memSink) json(t *testing.T) []map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []map[string]any
	for _, e := range m.events {
		raw, err := json.Marshal(e)
		require.NoError(t, err)
		var obj map[string]any
		require.NoError(t, json.Unmarshal(raw, &obj))
		out = append(out, obj)
	}
	return out
}

func fixedClock() func() time.Time {
	t := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	return func() time.Time { return t }
}

func TestTrackerEmitsTheNodeEventShapes(t *testing.T) {
	sink := &memSink{}
	tr := NewTracker("scrape-seasonal-x", sink, 4, nil, fixedClock())
	ctx := context.Background()

	tr.RunStarted("seasonal -s WINTER_2027", 50)
	season := tr.Enqueue(ctx, Data{"url": "https://myanimelist.net/anime/season/2027/winter", "seasonYear": "WINTER_2027"})
	require.NotNil(t, season)
	assert.Equal(t, "season:winter_2027", season.ID)

	taskCtx, scope := tr.Start(ctx, season, 0)
	anime := tr.Enqueue(taskCtx, Data{"url": "https://myanimelist.net/anime/5114/Fullmetal_Alchemist__Brotherhood", "seasonYear": "WINTER_2027", "title": "FMA:B"})
	require.NotNil(t, anime)
	tr.Finish(season, scope)
	tr.RunSummary()

	events := sink.json(t)
	require.Len(t, events, 6)
	assert.Equal(t, "run.started", events[0]["ev"])
	assert.EqualValues(t, 1, events[0]["v"])
	base := seqBase(fixedClock()())
	assert.EqualValues(t, base+1, events[0]["seq"], "seq starts from the clock")
	assert.Equal(t, "scrape-seasonal-x", events[0]["run"])

	queued := events[1]
	assert.Equal(t, "item.queued", queued["ev"])
	assert.Nil(t, queued["parent"], "the first batch has a null parent")
	assert.Equal(t, "Winter 2027 season page", queued["label"])
	assert.EqualValues(t, 4, queued["maxAttempts"])

	assert.Equal(t, "item.started", events[2]["ev"])

	child := events[3]
	assert.Equal(t, "anime:5114", child["id"])
	assert.Equal(t, "season:winter_2027", child["parent"])
	assert.Equal(t, "FMA:B", child["label"])
	assert.Equal(t, "anime", child["kind"])

	finished := events[4]
	assert.Equal(t, "item.finished", finished["ev"])
	assert.Equal(t, "ok", finished["outcome"])
	assert.Equal(t, []any{}, finished["warnings"], "warnings is always an array")
	_, hasLabel := finished["label"]
	assert.False(t, hasLabel, "label only when one was learned")

	summary := events[5]
	assert.Equal(t, "run.summary", summary["ev"])
	assert.EqualValues(t, 2, summary["known"])
	assert.EqualValues(t, 1, summary["ok"])
	for i, e := range events {
		assert.EqualValues(t, base+int64(i)+1, e["seq"])
	}
}

// Two processes of one run (the AniList CronJob's anime, then manga pass):
// the second's seqs carry on above the first's, so neither scraper-api's
// order nor JetStream's de-duplication on <run>-<seq> mixes them up.
func TestTrackerSeqKeepsRisingAcrossPasses(t *testing.T) {
	now := time.Date(2026, 12, 14, 3, 18, 30, 0, time.UTC)
	clock := func() time.Time { return now }
	first := &memSink{}
	tr := NewTracker("r", first, 1, nil, clock)
	tr.RunStarted("sync anilist --kind anime", 1)
	for i := 0; i < 1000; i++ {
		q := tr.Enqueue(context.Background(), Data{"type": "anilist", "id": i, "url": fmt.Sprintf("https://anilist.co/anime/%d", i)})
		_, scope := tr.Start(context.Background(), q, 1)
		tr.Finish(q, scope)
	}
	tr.RunSummary()
	// 3002 events, all stamped in the same instant: the next pass, a second
	// (a million microseconds) later, still starts above them.
	now = now.Add(time.Second)
	second := &memSink{}
	NewTracker("r", second, 1, nil, clock).RunStarted("sync anilist --kind manga", 1)

	a, b := first.json(t), second.json(t)
	last := int64(a[len(a)-1]["seq"].(float64))
	next := int64(b[0]["seq"].(float64))
	assert.Greater(t, next, last)
	assert.Less(t, float64(next), float64(1<<53), "a seq stays exact as a JSON number")
	prev := int64(0)
	for _, e := range a {
		seq := int64(e["seq"].(float64))
		assert.Greater(t, seq, prev, "strictly increasing")
		prev = seq
	}
}

func TestTrackerMarksWarningsPartialAndKeepsTheLearnedLabel(t *testing.T) {
	sink := &memSink{}
	tr := NewTracker("r", sink, 4, nil, fixedClock())
	item := tr.Enqueue(context.Background(), URLData("https://myanimelist.net/anime/1/Cowboy_Bebop"))
	ctx, scope := tr.Start(context.Background(), item, 3)
	ScopeFrom(ctx).NoteWarning("Page load timed out")
	LabelCurrentItem(ctx, "Cowboy Bebop")
	tr.Finish(item, scope)

	events := sink.json(t)
	finished := events[len(events)-1]
	assert.Equal(t, "partial", finished["outcome"])
	assert.Equal(t, []any{"Page load timed out"}, finished["warnings"])
	assert.Equal(t, "Cowboy Bebop", finished["label"])
	assert.Equal(t, 0, tr.Counts().OK)
	assert.Equal(t, 1, tr.Counts().Partial)
}

func TestTrackerQueuesAVoiceActorOncePerRun(t *testing.T) {
	tr := NewTracker("r", &memSink{}, 4, nil, fixedClock())
	ctx := context.Background()
	first := tr.Enqueue(ctx, Data{"url": "https://myanimelist.net/people/118/Romi_Park", "type": "voice_actor"})
	again := tr.Enqueue(ctx, Data{"url": "https://myanimelist.net/people/118/Romi_Park/", "type": "voice_actor"})
	assert.NotNil(t, first)
	assert.Nil(t, again)
	assert.Equal(t, 1, tr.DedupedCount())
}

func TestTrackerFailureAndLateFinish(t *testing.T) {
	sink := &memSink{}
	tr := NewTracker("r", sink, 4, nil, fixedClock())
	item := tr.Enqueue(context.Background(), URLData("https://myanimelist.net/anime/1/x"))
	_, scope := tr.Start(context.Background(), item, 0)
	tr.Fail(item, errors.New("Timeout hit: 300000"), true)
	// The handler finishing after its attempt was given up on is noise.
	tr.Finish(item, scope)

	events := sink.json(t)
	failed := events[len(events)-1]
	assert.Equal(t, "item.failed", failed["ev"])
	assert.Equal(t, true, failed["willRetry"])
	assert.Equal(t, "timeout", failed["errorClass"])
}

func TestClassifyItemAndLabels(t *testing.T) {
	cases := []struct {
		data Data
		kind Kind
	}{
		{Data{"url": "https://myanimelist.net/anime/1/x", "type": "characters_staff"}, KindCast},
		{Data{"url": "https://myanimelist.net/manga/2/x", "type": "manga_characters"}, KindMangaCast},
		{URLData("https://myanimelist.net/topanime.php?limit=50"), KindListing},
		{URLData("https://myanimelist.net/anime.php?o=9"), KindListing},
		{URLData("https://myanimelist.net/character/417/Lelouch"), KindCharacter},
		{URLData("https://myanimelist.net/people/118/Romi_Park"), KindPerson},
		{URLData("https://myanimelist.net/manga/2/Berserk"), KindManga},
		{URLData("https://myanimelist.net/anime/5114/x"), KindAnime},
		{URLData("https://example.com/"), KindPage},
	}
	for _, c := range cases {
		assert.Equal(t, c.kind, ClassifyItem(c.data), c.data.URL())
	}
	assert.Equal(t, "Fullmetal Alchemist: Brotherhood", TitleFromURL("https://myanimelist.net/anime/5114/Fullmetal_Alchemist__Brotherhood"))
	assert.Equal(t, "Park, Romi", LabelFor(KindPerson, Data{"url": "u", "familyName": "Park", "givenName": "Romi"}, ""))
	assert.Equal(t, `anime "Bebop" (u)`, DescribeItem(KindAnime, "Bebop", "u"))
	assert.Equal(t, "database", string(ClassifyError("ERROR: duplicate key value violates unique constraint (SQLSTATE 23505)")))
}

func TestDropFailsWithoutRetryOrLogLine(t *testing.T) {
	sink := &memSink{}
	var logged []string
	tr := NewTracker("r", sink, 4, func(level, msg, item string) { logged = append(logged, msg) }, fixedClock())
	q := tr.Enqueue(context.Background(), URLData("https://myanimelist.net/anime/1/a"))
	tr.Drop(q, errors.New("not run, the run stopped: blocked"))
	assert.Empty(t, logged)
	assert.Equal(t, 1, tr.Counts().Failed)
	last := sink.events[len(sink.events)-1].(*ItemFailed)
	assert.False(t, last.WillRetry)
	assert.Equal(t, "not run, the run stopped: blocked", last.Error)
}

// run.expected is the contract with scraper-api's fold: {expected, more},
// sent only when the estimate changes.
func TestTrackerExpectSendsChangesOnly(t *testing.T) {
	sink := &memSink{}
	tr := NewTracker("scrape-anilist-x", sink, 1, nil, fixedClock())
	tr.RunStarted("sync anilist --all", 1)
	tr.Expect(120, true)
	tr.Expect(120, true) // no change: not sent
	tr.Expect(4870, true)
	tr.Expect(4870, false)
	tr.Expect(-3, false) // never negative

	events := sink.json(t)
	require.Len(t, events, 5)
	want := []struct {
		n    float64
		more bool
	}{{120, true}, {4870, true}, {4870, false}, {0, false}}
	for i, w := range want {
		e := events[i+1]
		assert.Equal(t, "run.expected", e["ev"])
		assert.EqualValues(t, EventVersion, e["v"])
		assert.EqualValues(t, seqBase(fixedClock()())+int64(i)+2, e["seq"])
		assert.Equal(t, w.n, e["expected"])
		assert.Equal(t, w.more, e["more"])
	}
}
