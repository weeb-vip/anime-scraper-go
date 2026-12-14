package catalog

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/source_record"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

var now = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

func newMerger() (*Merger, *fakeData, *fakeMedia, *fakeTagger) {
	d, m, tg := newFakeData(), newFakeMedia(), &fakeTagger{}
	return &Merger{Data: d, Media: m, Tagger: tg, Log: quietLog(), Now: func() time.Time { return now }}, d, m, tg
}

func day(y, mo, d int) time.Time { return time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC) }

func changed(p *Plan) map[string]any {
	out := map[string]any{}
	for _, c := range p.Changes {
		out[c.Column] = columnValue(c.New)
	}
	return out
}

func mergeAndApply(t *testing.T, mg *Merger, id string, rec *Record, isNew bool) *Plan {
	t.Helper()
	plan, err := mg.Plan(context.Background(), rec.Ref.Kind, id, rec, isNew)
	require.NoError(t, err)
	require.NoError(t, mg.Apply(context.Background(), plan, rec))
	return plan
}

func TestMergePrecedence(t *testing.T) {
	mg, d, m, _ := newMerger()
	// Today's row, all scraped from MAL, no provenance yet.
	m.rows["a1"] = Values{
		FieldTitleEn:   "MAL English",
		FieldSynopsis:  "MAL synopsis",
		FieldEpisodes:  64,
		FieldDuration:  "24 min. per ep.",
		FieldStatus:    "Currently Airing",
		FieldStartDate: day(2009, 4, 5),
	}
	rec := animeRecord("5114", "5114")
	rec.Titles = []Title{{Lang: "en", Text: "AniList English"}, {Lang: "romaji", Text: "Hagane"}}
	rec.Synopsis = ptr("AniList synopsis")
	rec.Episodes = ptr(65)
	rec.DurationMin = ptr(25)
	rec.Status = ptr("FINISHED")
	rec.StartDate = &Date{2009, 4, 5}
	rec.EndDate = &Date{2010, 7, 4}
	rec.Score = ptr(90.0)
	rec.Popularity = ptr(1000)

	plan := mergeAndApply(t, mg, "a1", rec, false)
	assert.Equal(t, map[string]any{
		"title_en":     "AniList English", // anilist before myanimelist
		"title_romaji": "Hagane",
		"synopsis":     "AniList synopsis",
		"status":       "Finished Airing", // AniList's enum in MAL's words
		"end_date":     day(2010, 7, 4),
	}, changed(plan), "episodes and duration stay MAL's; same start date is no change")

	for col, src := range map[string]string{
		"title_en": "anilist", "title_romaji": "anilist", "synopsis": "anilist",
		"status": "anilist", "start_date": "anilist", "end_date": "anilist",
		"episodes": "myanimelist", "duration": "myanimelist",
	} {
		assert.Equal(t, src, d.provSource(taxonomy.MediaAnime, "a1", col), col)
	}
	_, scoreWritten := m.updates["a1"]["score"]
	assert.False(t, scoreWritten, "scores never merged")
}

func TestMergeLockedFieldKept(t *testing.T) {
	mg, d, m, _ := newMerger()
	m.rows["a1"] = Values{FieldSynopsis: "Hand-written by an admin"}
	require.NoError(t, d.LockField(context.Background(), "anime", "a1", "synopsis", "admin", true))
	rec := animeRecord("1", "")
	rec.Synopsis = ptr("AniList synopsis")

	plan := mergeAndApply(t, mg, "a1", rec, false)
	assert.NotContains(t, changed(plan), "synopsis")
	assert.Equal(t, []string{"synopsis"}, plan.Locked)
	assert.Equal(t, "Hand-written by an admin", m.rows["a1"][FieldSynopsis])
	assert.Equal(t, "admin", d.provSource(taxonomy.MediaAnime, "a1", "synopsis"))
}

func TestMergeSourceLackingFieldIsSkipped(t *testing.T) {
	mg, _, m, _ := newMerger()
	m.rows["a1"] = Values{FieldSynopsis: "MAL synopsis"}
	rec := animeRecord("1", "") // no synopsis
	plan := mergeAndApply(t, mg, "a1", rec, false)
	assert.NotContains(t, changed(plan), "synopsis")
	assert.Equal(t, "MAL synopsis", m.rows["a1"][FieldSynopsis])
}

func TestMergeNeverClears(t *testing.T) {
	mg, d, m, _ := newMerger()
	m.rows["a1"] = Values{FieldSynopsis: "Old AniList synopsis"}
	d.prov[key("anime", "a1", "synopsis")] = provRow("a1", "synopsis", "anilist")
	rec := animeRecord("1", "") // AniList no longer has one
	plan := mergeAndApply(t, mg, "a1", rec, false)
	assert.NotContains(t, changed(plan), "synopsis")
	assert.Equal(t, "Old AniList synopsis", m.rows["a1"][FieldSynopsis])
}

func TestMergeEpisodesFillFromAniListWhenMALHasNone(t *testing.T) {
	mg, d, m, _ := newMerger()
	m.rows["a1"] = Values{}
	rec := animeRecord("1", "")
	rec.Episodes = ptr(12)
	rec.DurationMin = ptr(24)
	plan := mergeAndApply(t, mg, "a1", rec, false)
	assert.Equal(t, 12, changed(plan)["episodes"])
	assert.Equal(t, "24 min. per ep.", changed(plan)["duration"])
	assert.Equal(t, "anilist", d.provSource(taxonomy.MediaAnime, "a1", "episodes"))
}

func TestMergeStaleSourceDemoted(t *testing.T) {
	mg, d, m, _ := newMerger()
	m.rows["a1"] = Values{}
	// AniList's record of the title is 100 days old.
	stored := animeRecord("1", "")
	stored.Synopsis = ptr("Stale AniList synopsis")
	raw, _ := json.Marshal(stored)
	d.ids[key("anime", "anilist", "1")] = external_id.ExternalID{MediaKind: "anime", Source: "anilist", SourceID: "1", MediaID: "a1"}
	d.records[key("anime", "anilist", "1")] = source_record.SourceRecord{
		MediaKind: "anime", Source: "anilist", SourceID: "1", Record: string(raw), FetchedAt: now.Add(-100 * 24 * time.Hour),
	}
	// A fresh kitsu record: kitsu is after anilist in the list, but AniList
	// is stale and drops to the end.
	rec := &Record{
		Ref:      Ref{Kind: taxonomy.MediaAnime, Source: taxonomy.SourceKitsu, SourceID: "k1"},
		Synopsis: ptr("Fresh Kitsu synopsis"),
	}
	plan := mergeAndApply(t, mg, "a1", rec, false)
	assert.Equal(t, "Fresh Kitsu synopsis", changed(plan)["synopsis"])
	assert.Equal(t, []string{"anilist"}, plan.Stale)

	// Not stale: AniList wins.
	d.records[key("anime", "anilist", "1")] = source_record.SourceRecord{
		MediaKind: "anime", Source: "anilist", SourceID: "1", Record: string(raw), FetchedAt: now.Add(-89 * 24 * time.Hour),
	}
	plan = mergeAndApply(t, mg, "a1", rec, false)
	assert.Equal(t, "Stale AniList synopsis", changed(plan)["synopsis"])
	assert.Empty(t, plan.Stale)
}

// A retired id's stored record is not merged: the live source wins even
// though the retired one is ahead of it in precedence.
func TestMergeIgnoresARetiredIDsRecord(t *testing.T) {
	mg, d, m, _ := newMerger()
	m.rows["a1"] = Values{}
	stored := animeRecord("1", "")
	stored.Synopsis = ptr("Retired AniList synopsis")
	raw, _ := json.Marshal(stored)
	retired := now.Add(-time.Hour)
	d.ids[key("anime", "anilist", "1")] = external_id.ExternalID{MediaKind: "anime", Source: "anilist", SourceID: "1", MediaID: "a1", RetiredAt: &retired}
	d.records[key("anime", "anilist", "1")] = source_record.SourceRecord{
		MediaKind: "anime", Source: "anilist", SourceID: "1", Record: string(raw), FetchedAt: now,
	}
	rec := &Record{
		Ref:      Ref{Kind: taxonomy.MediaAnime, Source: taxonomy.SourceKitsu, SourceID: "k1"},
		Synopsis: ptr("Live Kitsu synopsis"),
	}
	plan := mergeAndApply(t, mg, "a1", rec, false)
	assert.Equal(t, "Live Kitsu synopsis", changed(plan)["synopsis"])
}

func TestMergePartialDates(t *testing.T) {
	mg, _, m, _ := newMerger()

	// Empty column: a month-precision date is stored as the 1st.
	m.rows["a1"] = Values{}
	rec := animeRecord("1", "")
	rec.StartDate = &Date{Year: 2027, Month: 4}
	rec.EndDate = &Date{Year: 2027} // a year alone is never stored
	plan := mergeAndApply(t, mg, "a1", rec, false)
	assert.Equal(t, day(2027, 4, 1), changed(plan)["start_date"])
	assert.NotContains(t, changed(plan), "end_date")

	// A full date from a later source beats a partial one from the first.
	m.rows["a2"] = Values{FieldStartDate: day(2027, 4, 10)}
	plan = mergeAndApply(t, mg, "a2", rec, false)
	assert.NotContains(t, changed(plan), "start_date")
	assert.Equal(t, day(2027, 4, 10), m.rows["a2"][FieldStartDate])

	// Then AniList learns the day: it wins.
	rec.StartDate = &Date{2027, 4, 7}
	plan = mergeAndApply(t, mg, "a2", rec, false)
	assert.Equal(t, day(2027, 4, 7), changed(plan)["start_date"])
}

func TestMergeImageHighestResolution(t *testing.T) {
	mg, d, m, _ := newMerger()
	m.rows["a1"] = Values{FieldImage: Image{URL: "https://cdn.myanimelist.net/images/anime/1/1.jpg"}}
	rec := animeRecord("1", "")
	rec.ImageURL = ptr("https://s4.anilist.co/x.jpg")
	rec.ImageWidth = ptr(460)
	plan := mergeAndApply(t, mg, "a1", rec, false)
	assert.Equal(t, "https://s4.anilist.co/x.jpg", changed(plan)["image_url"])
	assert.Equal(t, "anilist", d.provSource(taxonomy.MediaAnime, "a1", "image_url"))

	// A smaller one does not replace it (the current image keeps its width
	// through its provenance).
	m.rows["a2"] = Values{FieldImage: Image{URL: "https://s4.anilist.co/big.jpg"}}
	d.prov[key("anime", "a2", "image_url")] = provRow("a2", "image_url", "anilist")
	// AniList still has a live record of a2 (without the image field).
	alRaw, _ := json.Marshal(animeRecord("2", ""))
	d.ids[key("anime", "anilist", "2")] = external_id.ExternalID{MediaKind: "anime", Source: "anilist", SourceID: "2", MediaID: "a2"}
	d.records[key("anime", "anilist", "2")] = source_record.SourceRecord{MediaKind: "anime", Source: "anilist", SourceID: "2", Record: string(alRaw), FetchedAt: now}
	rec2 := &Record{Ref: Ref{Kind: taxonomy.MediaAnime, Source: taxonomy.SourceKitsu, SourceID: "k"}, ImageURL: ptr("https://kitsu/small.jpg"), ImageWidth: ptr(100)}
	plan = mergeAndApply(t, mg, "a2", rec2, false)
	assert.NotContains(t, changed(plan), "image_url")
}

// An unreadable record supports nothing: the row's value no longer stands
// for its source when that source's only record cannot be read.
func TestMergeUnreadableRecordIsNotLive(t *testing.T) {
	mg, d, m, _ := newMerger()
	m.rows["a2"] = Values{FieldImage: Image{URL: "https://s4.anilist.co/big.jpg"}}
	d.prov[key("anime", "a2", "image_url")] = provRow("a2", "image_url", "anilist")
	d.ids[key("anime", "anilist", "2")] = external_id.ExternalID{MediaKind: "anime", Source: "anilist", SourceID: "2", MediaID: "a2"}
	d.records[key("anime", "anilist", "2")] = source_record.SourceRecord{MediaKind: "anime", Source: "anilist", SourceID: "2", Record: "{not json", FetchedAt: now}
	rec := &Record{Ref: Ref{Kind: taxonomy.MediaAnime, Source: taxonomy.SourceKitsu, SourceID: "k"}, ImageURL: ptr("https://kitsu/small.jpg"), ImageWidth: ptr(100)}
	plan := mergeAndApply(t, mg, "a2", rec, false)
	assert.Equal(t, "https://kitsu/small.jpg", changed(plan)["image_url"])
}

func TestMergeWorkPublicationPrecedence(t *testing.T) {
	mg, _, m, _ := newMerger()
	m.rows["w1"] = Values{FieldChapters: 380, FieldStatus: "Publishing"}
	rec := &Record{
		Ref:      Ref{Kind: taxonomy.MediaWork, Source: taxonomy.SourceAniList, SourceID: "30002"},
		Status:   ptr("HIATUS"),
		Chapters: ptr(381),
		Volumes:  ptr(42),
		Episodes: ptr(3), // not a work column
	}
	plan := mergeAndApply(t, mg, "w1", rec, false)
	assert.Equal(t, map[string]any{"volumes": 42}, changed(plan),
		"MAL before AniList for chapters and publication status; volumes filled")
}

func TestMergeSourceWorkFromRelation(t *testing.T) {
	mg, d, m, _ := newMerger()
	m.rows["a1"] = Values{}
	d.ids[key("work", "anilist", "30002")] = external_id.ExternalID{MediaKind: "work", Source: "anilist", SourceID: "30002", MediaID: "w1"}
	rec := animeRecord("33", "")
	rec.Relations = []Relation{
		{Type: "sequel", Ref: Ref{Kind: taxonomy.MediaAnime, Source: "anilist", SourceID: "34"}},
		{Type: "source", Ref: Ref{Kind: taxonomy.MediaWork, Source: "anilist", SourceID: "99999"}}, // not ours
		{Type: "source", Ref: Ref{Kind: taxonomy.MediaWork, Source: "anilist", SourceID: "30002"}},
	}
	plan := mergeAndApply(t, mg, "a1", rec, false)
	assert.Equal(t, "w1", changed(plan)["source_work_id"])
}

// A retired id names no work: the relation resolves to nothing, as a
// retired id matches nothing.
func TestMergeSourceWorkSkipsARetiredID(t *testing.T) {
	mg, d, m, _ := newMerger()
	m.rows["a1"] = Values{}
	gone := time.Now()
	d.ids[key("work", "anilist", "30002")] = external_id.ExternalID{MediaKind: "work", Source: "anilist", SourceID: "30002", MediaID: "w1", RetiredAt: &gone}
	rec := animeRecord("33", "")
	rec.Relations = []Relation{{Type: "source", Ref: Ref{Kind: taxonomy.MediaWork, Source: "anilist", SourceID: "30002"}}}
	plan := mergeAndApply(t, mg, "a1", rec, false)
	assert.NotContains(t, changed(plan), "source_work_id")
}

func TestMergeNewRowIsAttributedToItsSource(t *testing.T) {
	mg, d, m, tg := newMerger()
	m.rows["n1"] = Values{FieldTitleEn: "English 1"}
	rec := animeRecord("1", "")
	rec.Tags = []taxonomy.SourceTag{{Source: "anilist", Key: "genre:action", Name: "Action"}}
	plan := mergeAndApply(t, mg, "n1", rec, true)
	assert.NotContains(t, changed(plan), "title_en")
	assert.Equal(t, "anilist", d.provSource(taxonomy.MediaAnime, "n1", "title_en"))
	assert.Equal(t, []string{"anime/n1/anilist"}, tg.calls)
	assert.Equal(t, rec.Tags, tg.tags)
}

func TestMergeWithoutTagger(t *testing.T) {
	mg, _, m, _ := newMerger()
	mg.Tagger = nil
	m.rows["a1"] = Values{}
	rec := animeRecord("1", "")
	rec.Tags = []taxonomy.SourceTag{{Source: "anilist", Key: "tag:1"}}
	mergeAndApply(t, mg, "a1", rec, false)
}

func TestMergeIsIdempotent(t *testing.T) {
	mg, d, m, _ := newMerger()
	m.rows["a1"] = Values{FieldTitleEn: "MAL"}
	rec := animeRecord("1", "")
	mergeAndApply(t, mg, "a1", rec, false)
	writes := d.writes
	plan := mergeAndApply(t, mg, "a1", rec, false)
	assert.Empty(t, plan.Changes)
	assert.Empty(t, plan.Provenance)
	assert.Equal(t, writes, d.writes)
}

func TestDurationText(t *testing.T) {
	assert.Equal(t, "24 min. per ep.", durationText(24, ptr("TV"), ptr(12)))
	assert.Equal(t, "1 hr. 55 min.", durationText(115, ptr("MOVIE"), ptr(1)))
	assert.Equal(t, "2 hr.", durationText(120, ptr("MOVIE"), nil))
	assert.Equal(t, "45 min.", durationText(45, ptr("SPECIAL"), ptr(1)))
}

func TestPrecedenceOrder(t *testing.T) {
	assert.Equal(t, []string{"anilist", "myanimelist", "kitsu"}, Precedence(taxonomy.MediaAnime, FieldTitleEn))
	assert.Equal(t, []string{"myanimelist", "kitsu", "anilist"}, order(taxonomy.MediaAnime, FieldSynopsis, map[string]bool{"anilist": true}))
	assert.Equal(t, []string{"mangaupdates", "myanimelist", "anilist"}, Precedence(taxonomy.MediaWork, FieldStatus))
	assert.Equal(t, []string{"anilist", "myanimelist"}, Precedence(taxonomy.MediaAnime, FieldStatus))
	assert.Nil(t, Precedence(taxonomy.MediaAnime, FieldImage))
}
