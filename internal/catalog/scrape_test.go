package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/source_record"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

func newScrapeMerge() (*ScrapeMerge, *fakeData, *fakeMedia) {
	d, m := newFakeData(), newFakeMedia()
	sm := NewScrapeMerge(d, m, quietLog())
	sm.Merger.Now = func() time.Time { return now }
	return sm, d, m
}

func malAnimeRecord(id string) *Record {
	return &Record{
		Ref: Ref{Kind: taxonomy.MediaAnime, Source: taxonomy.SourceMyAnimeList, SourceID: id},
		URL: "https://myanimelist.net/anime/" + id,
	}
}

// storeAniList puts an AniList record of a1 in source_record, fetched age ago.
func storeAniList(d *fakeData, rec *Record, age time.Duration) {
	raw, _ := json.Marshal(rec)
	d.ids[key("anime", "anilist", rec.Ref.SourceID)] = external_id.ExternalID{MediaKind: "anime", Source: "anilist", SourceID: rec.Ref.SourceID, MediaID: "a1"}
	d.records[key("anime", "anilist", rec.Ref.SourceID)] = source_record.SourceRecord{
		MediaKind: "anime", Source: "anilist", SourceID: rec.Ref.SourceID, Record: string(raw), FetchedAt: now.Add(-age),
	}
}

func TestScrapeMergeRespectsPrecedenceAndLocks(t *testing.T) {
	sm, d, m := newScrapeMerge()
	ctx := context.Background()
	// a1 after an AniList sync: AniList owns the titles, synopsis and
	// status; an admin locked the end date.
	m.rows["a1"] = Values{
		FieldTitleEn:  "AniList English",
		FieldSynopsis: "AniList synopsis",
		FieldStatus:   "Finished Airing",
		FieldEpisodes: 64,
		FieldEndDate:  day(2010, 7, 4),
		FieldImage:    Image{URL: "https://s4.anilist.co/cover.jpg"},
	}
	al := animeRecord("5114", "5114")
	al.Titles = []Title{{Lang: "en", Text: "AniList English"}}
	al.Synopsis = ptr("AniList synopsis")
	al.Status = ptr("FINISHED")
	al.ImageURL = ptr("https://s4.anilist.co/cover.jpg")
	al.ImageWidth = ptr(460)
	storeAniList(d, al, 24*time.Hour)
	for col, src := range map[string]string{"title_en": "anilist", "synopsis": "anilist", "status": "anilist", "episodes": "anilist", "image_url": "anilist"} {
		d.prov[key("anime", "a1", col)] = provRow("a1", col, src)
	}
	require.NoError(t, d.LockField(ctx, "anime", "a1", "end_date", "admin", true))

	vals := Values{
		FieldTitleEn:  "MAL English",
		FieldSynopsis: "MAL synopsis",
		FieldStatus:   "Currently Airing",
		FieldEpisodes: 65,
		FieldDuration: "24 min. per ep.",
		FieldEndDate:  day(2011, 1, 1),
		FieldImage:    Image{URL: "https://cdn.myanimelist.net/a.jpg", Width: NominalImageWidth(taxonomy.SourceMyAnimeList)},
	}
	rec := malAnimeRecord("5114")
	plan, err := sm.Merge(ctx, "a1", rec, vals, false)
	require.NoError(t, err)

	assert.Equal(t, map[string]any{
		"episodes": 65, // MAL is first for episode counts
		"duration": "24 min. per ep.",
	}, changed(plan), "AniList keeps titles, synopsis, status and the larger image")
	assert.Equal(t, []string{"end_date"}, plan.Locked)
	assert.Equal(t, "AniList English", m.rows["a1"][FieldTitleEn])
	assert.Equal(t, day(2010, 7, 4), m.rows["a1"][FieldEndDate], "locked")

	assert.Equal(t, "myanimelist", d.provSource(taxonomy.MediaAnime, "a1", "episodes"))
	assert.Equal(t, "myanimelist", d.provSource(taxonomy.MediaAnime, "a1", "duration"))
	assert.Equal(t, "anilist", d.provSource(taxonomy.MediaAnime, "a1", "title_en"))
	assert.Equal(t, "admin", d.provSource(taxonomy.MediaAnime, "a1", "end_date"))

	// MAL's record is kept, and the MAL id linked to the row.
	e := d.ids[key("anime", "myanimelist", "5114")]
	assert.Equal(t, "a1", e.MediaID)
	assert.Equal(t, external_id.MatchedSource, e.MatchedBy)
	_, stored := d.records[key("anime", "myanimelist", "5114")]
	assert.True(t, stored)
}

func TestScrapeMergeWinsWhenAniListIsStale(t *testing.T) {
	sm, d, m := newScrapeMerge()
	m.rows["a1"] = Values{FieldSynopsis: "Old AniList synopsis"}
	al := animeRecord("5114", "")
	al.Synopsis = ptr("Old AniList synopsis")
	storeAniList(d, al, 100*24*time.Hour)
	d.prov[key("anime", "a1", "synopsis")] = provRow("a1", "synopsis", "anilist")

	plan, err := sm.Merge(context.Background(), "a1", malAnimeRecord("5114"), Values{FieldSynopsis: "MAL synopsis"}, false)
	require.NoError(t, err)
	assert.Equal(t, "MAL synopsis", changed(plan)["synopsis"])
	assert.Equal(t, []string{"anilist"}, plan.Stale)
	assert.Equal(t, "myanimelist", d.provSource(taxonomy.MediaAnime, "a1", "synopsis"))
}

func TestScrapeMergeLegacyRowStaysMAL(t *testing.T) {
	sm, d, m := newScrapeMerge()
	// A row the scraper wrote before the catalog: no provenance, no records.
	m.rows["a1"] = Values{FieldTitleEn: "Old", FieldImage: Image{URL: "https://cdn.myanimelist.net/old.jpg"}}
	plan, err := sm.Merge(context.Background(), "a1", malAnimeRecord("1"), Values{
		FieldTitleEn: "New",
		FieldImage:   Image{URL: "https://cdn.myanimelist.net/new.jpg", Width: NominalImageWidth(taxonomy.SourceMyAnimeList)},
	}, false)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"title_en":  "New",
		"image_url": "https://cdn.myanimelist.net/new.jpg", // MAL's new picture replaces MAL's old one
	}, changed(plan))
	assert.Equal(t, "myanimelist", d.provSource(taxonomy.MediaAnime, "a1", "title_en"))
	assert.Equal(t, "myanimelist", d.provSource(taxonomy.MediaAnime, "a1", "image_url"))
}

func TestScrapeMergeNewRowRecordsProvenanceOnly(t *testing.T) {
	sm, d, m := newScrapeMerge()
	m.rows["a1"] = Values{FieldTitleEn: "Created", FieldEpisodes: 12}
	plan, err := sm.Merge(context.Background(), "a1", malAnimeRecord("9"), Values{FieldTitleEn: "Created", FieldEpisodes: 12}, true)
	require.NoError(t, err)
	assert.Empty(t, plan.Changes)
	assert.Equal(t, "myanimelist", d.provSource(taxonomy.MediaAnime, "a1", "title_en"))
	assert.Equal(t, "myanimelist", d.provSource(taxonomy.MediaAnime, "a1", "episodes"))
}

func TestScrapeMergeExternalIDRepointOnlyFromDeletedTitles(t *testing.T) {
	sm, d, m := newScrapeMerge()
	m.rows["a2"] = Values{}
	// Names a live title: never repointed, and MAL's record and merge stay
	// with that title (nothing filed under a2).
	d.ids[key("anime", "myanimelist", "5")] = external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "5", MediaID: "alive"}
	plan, err := sm.Merge(context.Background(), "a2", malAnimeRecord("5"), Values{FieldTitleEn: "x"}, true)
	require.NoError(t, err)
	assert.Equal(t, "alive", d.ids[key("anime", "myanimelist", "5")].MediaID)
	assert.Equal(t, "alive", plan.Foreign, "names the owner")
	assert.Empty(t, plan.Changes)
	assert.Empty(t, plan.Provenance)
	_, stored := d.records[key("anime", "myanimelist", "5")]
	assert.False(t, stored, "the record would join to the other title")
	assert.Empty(t, d.provSource(taxonomy.MediaAnime, "a2", "title_en"))

	// Names a deleted title: moved to the live one, so MAL's record
	// attaches to it.
	d.ids[key("anime", "myanimelist", "6")] = external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "6", MediaID: "gone"}
	d.deleted["gone"] = true
	_, err = sm.Merge(context.Background(), "a2", malAnimeRecord("6"), Values{FieldTitleEn: "x"}, true)
	require.NoError(t, err)
	e := d.ids[key("anime", "myanimelist", "6")]
	assert.Equal(t, "a2", e.MediaID)
	assert.Equal(t, external_id.MatchedSource, e.MatchedBy)
	recs, err := d.SourceRecordsForMedia(context.Background(), "anime", "a2")
	require.NoError(t, err)
	assert.Len(t, recs, 1, "MAL's record now belongs to a2")
}

func TestScrapeMergeSetFieldOnlyThatField(t *testing.T) {
	sm, d, m := newScrapeMerge()
	m.rows["a1"] = Values{FieldTitleEn: "Kept", FieldSourceWork: "w-old"}
	al := animeRecord("1", "")
	al.Titles = []Title{{Lang: "en", Text: "AniList title"}}
	storeAniList(d, al, time.Hour)

	plan, err := sm.SetField(context.Background(), taxonomy.MediaAnime, "a1", taxonomy.SourceMyAnimeList, FieldSourceWork, "w-new")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"source_work_id": "w-new"}, changed(plan), "the title is not decided")
	assert.Equal(t, map[string]string{"source_work_id": "myanimelist"}, plan.Provenance)

	// AniList's relation comes first when it has one.
	al.Relations = []Relation{{Type: "source", Ref: Ref{Kind: taxonomy.MediaWork, Source: "anilist", SourceID: "30"}}}
	storeAniList(d, al, time.Hour)
	d.ids[key("work", "anilist", "30")] = external_id.ExternalID{MediaKind: "work", Source: "anilist", SourceID: "30", MediaID: "w-anilist"}
	plan, err = sm.SetField(context.Background(), taxonomy.MediaAnime, "a1", taxonomy.SourceMyAnimeList, FieldSourceWork, "w-mal")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"source_work_id": "w-anilist"}, changed(plan))

	// Locked: untouched.
	require.NoError(t, d.LockField(context.Background(), "anime", "a1", "source_work_id", "admin", true))
	plan, err = sm.SetField(context.Background(), taxonomy.MediaAnime, "a1", taxonomy.SourceMyAnimeList, FieldSourceWork, "w-mal")
	require.NoError(t, err)
	assert.Empty(t, plan.Changes)
	assert.Equal(t, []string{"source_work_id"}, plan.Locked)
}

func TestMergedColumns(t *testing.T) {
	assert.Equal(t, []string{"duration", "end_date", "episodes", "image_url", "source_work_id", "start_date",
		"status", "synopsis", "title_en", "title_jp", "title_romaji"}, MergedColumns(taxonomy.MediaAnime))
	assert.Contains(t, MergedColumns(taxonomy.MediaWork), "published_from")
	assert.NotContains(t, MergedColumns(taxonomy.MediaAnime), "ranking")
}

func TestStatusEnumRoundTrips(t *testing.T) {
	for enum, word := range animeStatus {
		assert.Equal(t, enum, StatusEnum(taxonomy.MediaAnime, word))
	}
	for enum, word := range workStatus {
		assert.Equal(t, enum, StatusEnum(taxonomy.MediaWork, word))
	}
	assert.Empty(t, StatusEnum(taxonomy.MediaAnime, "Finished"), "a work's word is not an anime's")
}

// An unreadable stored record is a Warn for the sync, but only Info inside a
// scrape item (where a Warn makes the item partial).
func TestUnreadableStoredRecordLogLevel(t *testing.T) {
	for _, quiet := range []bool{false, true} {
		d, m := newFakeData(), newFakeMedia()
		var buf bytes.Buffer
		log := logger.New(logger.LevelDebug, &buf)
		var mg *Merger
		if quiet {
			mg = NewScrapeMerge(d, m, log).Merger
		} else {
			mg = &Merger{Data: d, Media: m, Log: log}
		}
		m.rows["a1"] = Values{}
		d.ids[key("anime", "anilist", "1")] = external_id.ExternalID{MediaKind: "anime", Source: "anilist", SourceID: "1", MediaID: "a1"}
		d.records[key("anime", "anilist", "1")] = source_record.SourceRecord{MediaKind: "anime", Source: "anilist", SourceID: "1", Record: "{not json", FetchedAt: now}
		_, err := mg.PlanValues(context.Background(), taxonomy.MediaAnime, "a1", Candidate{Source: taxonomy.SourceMyAnimeList, Values: Values{}}, false)
		require.NoError(t, err)
		want := "WARN"
		if quiet {
			want = "INFO"
		}
		other := "INFO"
		if quiet {
			other = "WARN"
		}
		assert.Contains(t, buf.String(), want+" ", "quiet=%v: %s", quiet, buf.String())
		assert.NotContains(t, buf.String(), other+" ", "quiet=%v: %s", quiet, buf.String())
		assert.Contains(t, buf.String(), "Unreadable anilist record 1")
	}
}

// The current image's owner only stands aside for its fresh value: a stored
// record of the owner may be older than the row.
func TestBestImageOnlyFreshOwnerReplacesCurrent(t *testing.T) {
	sm, d, m := newScrapeMerge()
	m.rows["a1"] = Values{FieldImage: Image{URL: "https://s4.anilist.co/new.jpg"}}
	d.prov[key("anime", "a1", "image_url")] = provRow("a1", "image_url", "anilist")
	al := animeRecord("1", "")
	al.ImageURL = ptr("https://s4.anilist.co/old.jpg")
	storeAniList(d, al, time.Hour)

	plan, err := sm.Merge(context.Background(), "a1", malAnimeRecord("1"), Values{
		FieldImage: Image{URL: "https://cdn.myanimelist.net/a.jpg", Width: NominalImageWidth(taxonomy.SourceMyAnimeList)},
	}, false)
	require.NoError(t, err)
	_, changed := changed(plan)["image_url"]
	assert.False(t, changed, "AniList's stored (older) record does not replace the row's newer AniList image")
}
