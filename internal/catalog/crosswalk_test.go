package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/field_provenance"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/source_record"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// mangaDexRecord is a MangaDex manga naming a MAL id and a MangaUpdates id.
func mangaDexRecord(id string, malID, muID string) *Record {
	rec := &Record{
		Ref:    Ref{Kind: taxonomy.MediaWork, Source: taxonomy.SourceMangaDex, SourceID: id},
		Titles: []Title{{Lang: "romaji", Text: "Title " + id}},
		Status: ptr("RELEASING"),
		Tags:   []taxonomy.SourceTag{{Source: taxonomy.SourceMangaDex, Key: "tag:x", Name: "X"}},
	}
	if malID != "" {
		rec.CrossRefs = append(rec.CrossRefs, Ref{Kind: taxonomy.MediaWork, Source: taxonomy.SourceMyAnimeList, SourceID: malID})
	}
	if muID != "" {
		rec.CrossRefs = append(rec.CrossRefs, Ref{Kind: taxonomy.MediaWork, Source: taxonomy.SourceMangaUpdate, SourceID: muID})
	}
	return rec
}

func TestMatchExistingLinksTheCrosswalk(t *testing.T) {
	mt, d, m := newMatcher()
	m.malIDs[13] = "w1"

	got, err := mt.MatchExisting(context.Background(), mangaDexRecord("md-1", "13", "55099564912"), false)
	require.NoError(t, err)
	assert.Equal(t, "w1", got.MediaID)
	assert.Equal(t, MatchedByCrossRef, got.By)
	assert.Empty(t, m.created)

	mu := d.ids[key("work", "mangaupdates", "55099564912")]
	assert.Equal(t, "w1", mu.MediaID, "the MangaUpdates id is linked to the work")
	assert.Equal(t, external_id.MatchedCrossRef, mu.MatchedBy)
	assert.Equal(t, "w1", d.ids[key("work", "mangadex", "md-1")].MediaID)
	assert.Equal(t, "w1", d.ids[key("work", "myanimelist", "13")].MediaID)
}

func TestMatchExistingNeverCreates(t *testing.T) {
	mt, d, m := newMatcher()

	got, err := mt.MatchExisting(context.Background(), mangaDexRecord("md-2", "999", "55099564912"), false)
	require.NoError(t, err)
	assert.True(t, got.Unmatched())
	assert.Empty(t, got.MediaID)
	assert.Empty(t, m.created)
	assert.Zero(t, d.writes, "nothing is linked for a title that is not ours")

	// No MAL id at all: titles alone never match.
	got, err = mt.MatchExisting(context.Background(), mangaDexRecord("md-3", "", "55099564912"), false)
	require.NoError(t, err)
	assert.True(t, got.Unmatched())
}

func TestCrosswalkNeverRepointsAndReportsConflicts(t *testing.T) {
	mt, d, m := newMatcher()
	m.malIDs[13] = "w1"
	d.ids[key("work", "mangaupdates", "55099564912")] = external_id.ExternalID{MediaKind: "work", Source: "mangaupdates", SourceID: "55099564912", MediaID: "w2"}

	got, err := mt.MatchExisting(context.Background(), mangaDexRecord("md-1", "13", "55099564912"), false)
	require.NoError(t, err)
	// The MangaUpdates link is a crossref too: the first crossref that is
	// ours wins (MAL, listed first), the other is a conflict.
	assert.Equal(t, "w1", got.MediaID)
	require.Len(t, got.Conflicts, 1)
	assert.Contains(t, got.Conflicts[0], "mangaupdates:work:55099564912 is work w2")
	assert.Equal(t, "w2", d.ids[key("work", "mangaupdates", "55099564912")].MediaID, "never repointed")
}

func TestCreatedTitlesDoNotLinkThirdSourceCrossRefs(t *testing.T) {
	mt, d, _ := newMatcher()
	rec := mangaDexRecord("md-9", "77", "55099564912")
	got, err := mt.Match(context.Background(), rec, false)
	require.NoError(t, err)
	assert.True(t, got.Created())
	_, linked := d.ids[key("work", "mangaupdates", "55099564912")]
	assert.False(t, linked, "only a match to an existing title links a third source")
}

// matchOnlySource is a fakeSource that is match-only.
type matchOnlySource struct{ fakeSource }

func (s *matchOnlySource) Name() string { return taxonomy.SourceMangaDex }
func (s *matchOnlySource) Kinds() []taxonomy.MediaKind {
	return []taxonomy.MediaKind{taxonomy.MediaWork}
}
func (s *matchOnlySource) MatchOnly() bool { return true }

func TestSyncMatchOnlySkipsTitlesNotOurs(t *testing.T) {
	src := &matchOnlySource{fakeSource{records: map[string]*Record{
		"1": mangaDexRecord("1", "13", "55099564912"),
		"2": mangaDexRecord("2", "999", "11111111111"),
	}}}
	s, d, m := newSyncer(src, quietLog())
	m.malIDs[13] = "w1"
	m.rows["w1"] = Values{FieldStatus: "Finished"}

	sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}, IDs: []string{"1", "2"}})
	require.NoError(t, err)
	assert.Equal(t, Summary{Seen: 2, Matched: 1, Unmatched: 1}, sum)
	assert.Contains(t, sum.String(), "1 not ours (skipped)")
	assert.Empty(t, m.created)
	assert.Empty(t, m.updates["w1"], "MangaDex is in no precedence list: it never wins a field")
	_, stored := d.records[key("work", "mangadex", "2")]
	assert.False(t, stored, "a title not ours is not stored")
	_, stored = d.records[key("work", "mangadex", "1")]
	assert.True(t, stored)

	ids, err := d.SourceIDs(context.Background(), "work", "mangaupdates", 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"55099564912"}, ids)
}

func TestMangaUpdatesWinsWorkPublication(t *testing.T) {
	mt, d, m := newMatcher()
	m.rows["w1"] = Values{FieldStatus: "Publishing", FieldVolumes: 100, FieldChapters: 1000}
	d.ids[key("work", "mangaupdates", "55099564912")] = external_id.ExternalID{MediaKind: "work", Source: "mangaupdates", SourceID: "55099564912", MediaID: "w1"}
	rec := &Record{
		Ref:     Ref{Kind: taxonomy.MediaWork, Source: taxonomy.SourceMangaUpdate, SourceID: "55099564912"},
		Status:  ptr("HIATUS"),
		Volumes: ptr(116),
	}
	match, err := mt.MatchExisting(context.Background(), rec, false)
	require.NoError(t, err)
	assert.Equal(t, MatchedByExternalID, match.By)

	mg := &Merger{Data: d, Media: m, Log: quietLog()}
	plan, err := mg.Plan(context.Background(), taxonomy.MediaWork, "w1", rec, false)
	require.NoError(t, err)
	got := map[string]any{}
	for _, c := range plan.Changes {
		got[c.Column] = c.New
		assert.Equal(t, "mangaupdates", c.Source)
	}
	assert.Equal(t, map[string]any{"status": "On Hiatus", "volumes": 116}, got, "chapters: MangaUpdates does not say, MAL's stays")
}

// A match-only walk starts a progress item only for a title that is ours:
// three titles, one ours, exactly one item. A second run's unchanged title
// is still ours and still reported.
func TestSyncMatchOnlyReportsOnlyOurTitles(t *testing.T) {
	src := &matchOnlySource{fakeSource{records: map[string]*Record{
		"1": mangaDexRecord("1", "13", "55099564912"),
		"2": mangaDexRecord("2", "999", ""),
		"3": mangaDexRecord("3", "", ""),
	}}}
	s, _, m := newSyncer(src, quietLog())
	m.malIDs[13] = "w1"
	m.rows["w1"] = Values{FieldStatus: "Finished"}
	p := &recordingProgress{}
	s.Progress = p

	sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}})
	require.NoError(t, err)
	assert.Equal(t, Summary{Seen: 3, Matched: 1, Unmatched: 2}, sum)
	assert.Contains(t, sum.String(), "2 not ours (skipped)")
	assert.Equal(t, []string{"1"}, p.begun)
	assert.Equal(t, map[string]error{"1": nil}, p.ended)

	p2 := &recordingProgress{}
	s.Progress = p2
	sum, err = s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}})
	require.NoError(t, err)
	assert.Equal(t, 1, sum.Unchanged)
	assert.Equal(t, []string{"1"}, p2.begun)
}

// A match-only title that fails before it is known not to be ours is still
// reported (as failed), so failures never go missing.
func TestSyncMatchOnlyReportsFailures(t *testing.T) {
	src := &matchOnlySource{fakeSource{records: map[string]*Record{"1": mangaDexRecord("1", "13", "")}}}
	d, m := newFakeData(), newFakeMedia()
	m.malIDErr = errors.New("db down")
	s := NewPipeline(d, m, nil, quietLog()).Syncer(src)
	p := &recordingProgress{}
	s.Progress = p

	sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}})
	require.NoError(t, err)
	assert.Equal(t, 1, sum.Failed)
	assert.Equal(t, []string{"1"}, p.begun)
	require.Error(t, p.ended["1"])
}

// --limit counts titles that are ours for a match-only source: records
// that are not ours are read past. --max-read caps the records read.
func TestSyncMatchOnlyLimitCountsOurs(t *testing.T) {
	src := &matchOnlySource{fakeSource{records: map[string]*Record{
		"1": mangaDexRecord("1", "999", ""),
		"2": mangaDexRecord("2", "998", ""),
		"3": mangaDexRecord("3", "13", ""),
	}}}
	s, _, m := newSyncer(src, quietLog())
	m.malIDs[13] = "w1"
	m.rows["w1"] = Values{}

	sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork, Limit: 1}})
	require.NoError(t, err)
	assert.Equal(t, Summary{Seen: 3, Matched: 1, Unmatched: 2}, sum, "read on to the one that is ours")

	s2, _, m2 := newSyncer(&matchOnlySource{fakeSource{records: src.records}}, quietLog())
	m2.malIDs[13] = "w1"
	m2.rows["w1"] = Values{}
	sum, err = s2.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork, Limit: 1}, MaxRead: 2})
	require.NoError(t, err)
	assert.Equal(t, Summary{Seen: 2, Unmatched: 2}, sum, "the read cap stops it first")

	// The same through --ids: not trimmed to the limit before reading.
	s3, _, m3 := newSyncer(&matchOnlySource{fakeSource{records: src.records}}, quietLog())
	m3.malIDs[13] = "w1"
	m3.rows["w1"] = Values{}
	sum, err = s3.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork, Limit: 1}, IDs: []string{"1", "2", "3"}})
	require.NoError(t, err)
	assert.Equal(t, 1, sum.Matched)
}

// A work has one MangaUpdates id. When the MangaDex manga that gave it
// edits its link, the new id replaces the old; when another MangaDex manga
// names a different id for the same work, that is a conflict (Warn) and
// the work keeps its id.
func TestCrosswalkOneThirdSourceIDPerWork(t *testing.T) {
	muIDs := func(d *fakeData) []string {
		ids, err := d.SourceIDs(context.Background(), "work", "mangaupdates", 0)
		require.NoError(t, err)
		return ids
	}

	t.Run("the same manga edited its link", func(t *testing.T) {
		src := &matchOnlySource{fakeSource{records: map[string]*Record{"1": mangaDexRecord("1", "13", "11111111111")}}}
		var logs bytes.Buffer
		s, d, m := newSyncer(src, logger.New(logger.LevelInfo, &logs))
		m.malIDs[13] = "w1"
		m.rows["w1"] = Values{}
		_, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}})
		require.NoError(t, err)
		require.Equal(t, []string{"11111111111"}, muIDs(d))

		src.records["1"] = mangaDexRecord("1", "13", "22222222222")
		sum, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}})
		require.NoError(t, err)
		assert.Equal(t, 0, sum.Failed)
		assert.Equal(t, []string{"22222222222"}, muIDs(d))
		assert.Contains(t, logs.String(), "INFO [ScraperCommandModule] Replaced mangaupdates 11111111111 on work w1")
		assert.NotContains(t, logs.String(), "WARN")
	})

	// An editor moves both links of a MangaDex entry to another work: its
	// MAL link now names w2, while the entry is still ours on w1. Its new
	// MangaUpdates id is not linked to w1 and does not replace w1's.
	t.Run("the manga's links now name another work", func(t *testing.T) {
		src := &matchOnlySource{fakeSource{records: map[string]*Record{"1": mangaDexRecord("1", "13", "11111111111")}}}
		var logs bytes.Buffer
		s, d, m := newSyncer(src, logger.New(logger.LevelInfo, &logs))
		m.malIDs[13], m.malIDs[14] = "w1", "w2"
		m.rows["w1"], m.rows["w2"] = Values{}, Values{}
		_, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}})
		require.NoError(t, err)
		require.Equal(t, []string{"11111111111"}, muIDs(d))

		src.records["1"] = mangaDexRecord("1", "14", "22222222222")
		_, err = s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}})
		require.NoError(t, err)
		assert.Equal(t, []string{"11111111111"}, muIDs(d), "nothing linked to w1, nothing replaced")
		assert.Equal(t, "w1", d.ids[key("work", "mangaupdates", "11111111111")].MediaID)
		_, linked := d.ids[key("work", "mangaupdates", "22222222222")]
		assert.False(t, linked)
		assert.NotContains(t, logs.String(), "Replaced")
		assert.Contains(t, logs.String(), "WARN [ScraperCommandModule] Crossref conflict, left as it is: mangadex:work:1 also names mangaupdates:work:22222222222; not linked to work w1 while its other crossrefs name another title")
	})

	t.Run("another manga names a different id", func(t *testing.T) {
		src := &matchOnlySource{fakeSource{records: map[string]*Record{"1": mangaDexRecord("1", "13", "11111111111")}}}
		var logs bytes.Buffer
		s, d, m := newSyncer(src, logger.New(logger.LevelInfo, &logs))
		m.malIDs[13] = "w1"
		m.rows["w1"] = Values{}
		_, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}})
		require.NoError(t, err)

		// A second MangaDex entry for the same work (MAL 13 too).
		src.records = map[string]*Record{"2": mangaDexRecord("2", "13", "22222222222")}
		_, err = s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}})
		require.NoError(t, err)
		assert.Equal(t, []string{"11111111111"}, muIDs(d), "the work keeps its id")
		assert.Contains(t, logs.String(), "WARN [ScraperCommandModule] Crossref conflict, left as it is: mangadex:work:2 names mangaupdates:work:22222222222, but work w1 already has mangaupdates 11111111111")
	})
}

// The old id is replaced only when no other stored record of the work still
// names it: two MangaDex entries name 111; one edits its link to 222, the
// other still says 111, so that is a conflict, not an edit.
func TestCrosswalkKeepsAnIDAnotherRecordStillNames(t *testing.T) {
	src := &matchOnlySource{fakeSource{records: map[string]*Record{
		"1": mangaDexRecord("1", "13", "11111111111"),
		"2": mangaDexRecord("2", "13", "11111111111"),
	}}}
	var logs bytes.Buffer
	s, d, m := newSyncer(src, logger.New(logger.LevelInfo, &logs))
	m.malIDs[13] = "w1"
	m.rows["w1"] = Values{}
	_, err := s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}})
	require.NoError(t, err)

	src.records["1"] = mangaDexRecord("1", "13", "22222222222")
	_, err = s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}, IDs: []string{"1"}})
	require.NoError(t, err)
	ids, err := d.SourceIDs(context.Background(), "work", "mangaupdates", 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"11111111111"}, ids)
	assert.Contains(t, logs.String(), "WARN [ScraperCommandModule] Crossref conflict, left as it is: mangadex:work:1 names mangaupdates:work:22222222222, but work w1 already has mangaupdates 11111111111")
}

// An id retired as gone is never linked again by the crosswalk (no
// link/retire loop), and is no conflict; a new id for the work links.
func TestCrosswalkDoesNotRelinkARetiredID(t *testing.T) {
	src := &matchOnlySource{fakeSource{records: map[string]*Record{"1": mangaDexRecord("1", "13", "11111111111")}}}
	var logs bytes.Buffer
	s, d, m := newSyncer(src, logger.New(logger.LevelInfo, &logs))
	m.malIDs[13] = "w1"
	m.rows["w1"] = Values{}
	_, err := d.LinkExternalID(context.Background(), &external_id.ExternalID{MediaKind: "work", Source: "mangaupdates", SourceID: "11111111111", MediaID: "w1", MatchedBy: "crossref"})
	require.NoError(t, err)
	require.NoError(t, d.SoftRetireExternalID(context.Background(), "work", "mangaupdates", "11111111111"))

	_, err = s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}})
	require.NoError(t, err)
	assert.NotNil(t, d.ids[key("work", "mangaupdates", "11111111111")].RetiredAt, "still retired")
	ids, err := d.SourceIDs(context.Background(), "work", "mangaupdates", 0)
	require.NoError(t, err)
	assert.Empty(t, ids)
	assert.NotContains(t, logs.String(), "WARN")

	src.records["1"] = mangaDexRecord("1", "13", "22222222222")
	_, err = s.Run(context.Background(), SyncOptions{Query: DiscoverQuery{Kind: taxonomy.MediaWork}})
	require.NoError(t, err)
	ids, err = d.SourceIDs(context.Background(), "work", "mangaupdates", 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"22222222222"}, ids, "a retired id does not block a new one")
	_, kept := d.ids[key("work", "mangaupdates", "11111111111")]
	assert.True(t, kept, "the retired marker stays, so the old id is never linked again")
}

// Once MangaUpdates' id is retired, the status it supplied stops winning:
// with its provenance still on the row (as before this fix, or for rows
// retired earlier) the row's value no longer stands for MangaUpdates, and
// retiring clears that provenance anyway.
func TestRetiredMangaUpdatesNoLongerWinsStatus(t *testing.T) {
	setup := func() (*Merger, *fakeData) {
		_, d, m := newMatcher()
		m.rows["w1"] = Values{FieldStatus: "On Hiatus"}
		d.prov[key("work", "w1", "status")] = field_provenance.FieldProvenance{MediaKind: "work", MediaID: "w1", Field: "status", Source: "mangaupdates"}
		mu := &Record{Ref: Ref{Kind: taxonomy.MediaWork, Source: taxonomy.SourceMangaUpdate, SourceID: "55099564912"}, Status: ptr("HIATUS")}
		raw, _ := json.Marshal(mu)
		d.ids[key("work", "mangaupdates", "55099564912")] = external_id.ExternalID{MediaKind: "work", Source: "mangaupdates", SourceID: "55099564912", MediaID: "w1"}
		d.records[key("work", "mangaupdates", "55099564912")] = source_record.SourceRecord{MediaKind: "work", Source: "mangaupdates", SourceID: "55099564912", Record: string(raw), FetchedAt: now}
		return &Merger{Data: d, Media: m, Log: quietLog(), Now: func() time.Time { return now }}, d
	}
	mal := &Record{Ref: Ref{Kind: taxonomy.MediaWork, Source: taxonomy.SourceMyAnimeList, SourceID: "13"}, Status: ptr("FINISHED")}
	status := func(t *testing.T, mg *Merger) any {
		plan, err := mg.Plan(context.Background(), taxonomy.MediaWork, "w1", mal, false)
		require.NoError(t, err)
		for _, c := range plan.Changes {
			if c.Field == FieldStatus {
				return c.New
			}
		}
		return nil
	}

	mg, _ := setup()
	assert.Nil(t, status(t, mg), "MangaUpdates live: its status stands")

	// Retired with its provenance left on the row.
	mg, d := setup()
	at := now
	e := d.ids[key("work", "mangaupdates", "55099564912")]
	e.RetiredAt = &at
	d.ids[key("work", "mangaupdates", "55099564912")] = e
	assert.Equal(t, "Finished", status(t, mg))

	// Retired through the service: the provenance goes too.
	mg, d = setup()
	require.NoError(t, d.SoftRetireExternalID(context.Background(), "work", "mangaupdates", "55099564912"))
	assert.Empty(t, d.provSource(taxonomy.MediaWork, "w1", "status"))
	assert.Equal(t, "Finished", status(t, mg))

	// Removed (a replaced crosswalk id): the same.
	mg, d = setup()
	_, err := d.RetireExternalID(context.Background(), "work", "mangaupdates", "55099564912")
	require.NoError(t, err)
	assert.Empty(t, d.provSource(taxonomy.MediaWork, "w1", "status"))
	assert.Equal(t, "Finished", status(t, mg))
}
