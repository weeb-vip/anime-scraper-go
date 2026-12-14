package catalog

import (
	"bytes"
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/field_precedence"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// fakePrecedenceStore is field_precedence in memory.
type fakePrecedenceStore struct {
	rows  []field_precedence.FieldPrecedence
	err   error
	reads int
}

func (s *fakePrecedenceStore) All(context.Context) ([]field_precedence.FieldPrecedence, error) {
	s.reads++
	return s.rows, s.err
}

func row(kind, field string, sources ...string) field_precedence.FieldPrecedence {
	return field_precedence.FieldPrecedence{MediaKind: kind, Field: field, Sources: sources}
}

func mergerWithRows(rows ...field_precedence.FieldPrecedence) (*Merger, *fakeMedia) {
	mg, _, m, _ := newMerger()
	mg.Precedence = NewPrecedenceCache(&fakePrecedenceStore{rows: rows}, quietLog())
	return mg, m
}

func TestMergeDBOverrideChangesTheWinner(t *testing.T) {
	// The default puts AniList first for synopsis; the stored row puts MAL
	// first, so the MAL row's synopsis stays.
	mg, m := mergerWithRows(row("anime", "synopsis", "myanimelist", "anilist"))
	m.rows["a1"] = Values{FieldSynopsis: "MAL synopsis", FieldTitleEn: "MAL English"}
	rec := animeRecord("1", "")
	rec.Synopsis = ptr("AniList synopsis")

	plan := mergeAndApply(t, mg, "a1", rec, false)
	assert.NotContains(t, changed(plan), "synopsis", "MAL first by the stored row")
	assert.Equal(t, "MAL synopsis", m.rows["a1"][FieldSynopsis])
	assert.Equal(t, "myanimelist", plan.Provenance["synopsis"])
	// title_en has no row: the default (AniList first) applies.
	assert.Equal(t, "English 1", changed(plan)["title_en"], "missing row = default")
}

func TestMergeDBRowWithoutASourceNeverLetsItWin(t *testing.T) {
	// AniList is not in the stored list: it never wins title_en, even with
	// the column empty.
	mg, m := mergerWithRows(row("anime", "title_en", "myanimelist"))
	m.rows["a1"] = Values{}
	plan := mergeAndApply(t, mg, "a1", animeRecord("1", ""), false)
	assert.NotContains(t, changed(plan), "title_en")
	assert.Equal(t, "Romaji 1", changed(plan)["title_romaji"], "other fields still default")
}

func TestMergeDBRowWithABadSourceIgnoresIt(t *testing.T) {
	// "bogus" is dropped; the rest of the row applies.
	mg, m := mergerWithRows(row("anime", "synopsis", "bogus", "myanimelist", "anilist"))
	m.rows["a1"] = Values{FieldSynopsis: "MAL synopsis"}
	rec := animeRecord("1", "")
	rec.Synopsis = ptr("AniList synopsis")
	plan := mergeAndApply(t, mg, "a1", rec, false)
	assert.NotContains(t, changed(plan), "synopsis")
}

func TestResolvePrecedences(t *testing.T) {
	p, problems := ResolvePrecedences([]field_precedence.FieldPrecedence{
		row("anime", "synopsis", "bogus", "myanimelist", "myanimelist", "anilist"),
		row("anime", "title_en", "bogus"),            // nothing usable: default
		row("anime", "image", "anilist"),             // image has no list
		row("anime", "chapters", "myanimelist"),      // not an anime field
		row("film", "synopsis", "myanimelist"),       // unknown kind
		row("work", "status", "mangadex", "anilist"), // mangadex is a work source
		row("anime", "status", "mangaupdates"),       // ... but not an anime one
	})
	assert.Equal(t, []string{"myanimelist", "anilist"}, p.For(taxonomy.MediaAnime, FieldSynopsis))
	assert.Equal(t, Precedence(taxonomy.MediaAnime, FieldTitleEn), p.For(taxonomy.MediaAnime, FieldTitleEn))
	assert.Nil(t, p.For(taxonomy.MediaAnime, FieldImage))
	assert.Nil(t, p.For(taxonomy.MediaAnime, FieldChapters))
	assert.Equal(t, []string{"mangadex", "anilist"}, p.For(taxonomy.MediaWork, FieldStatus))
	assert.Equal(t, Precedence(taxonomy.MediaAnime, FieldStatus), p.For(taxonomy.MediaAnime, FieldStatus))
	assert.Equal(t, Precedence(taxonomy.MediaWork, FieldSynopsis), p.For(taxonomy.MediaWork, FieldSynopsis))
	assert.Len(t, problems, 8)
	joined := strings.Join(problems, "\n")
	for _, want := range []string{
		`anime/synopsis: unknown source "bogus", repeated source "myanimelist" ignored`,
		`anime/title_en: no usable source; the default list applies`,
		`anime/image: not a field with a source list`,
		`anime/chapters: not a field with a source list`,
		`film/synopsis: unknown kind`,
		`anime/status: unknown source "mangaupdates" ignored`,
	} {
		assert.Contains(t, joined, want)
	}

	// Resolving never touches the defaults.
	assert.Equal(t, []string{"anilist", "myanimelist", "kitsu"}, Precedence(taxonomy.MediaAnime, FieldSynopsis))
}

func TestPrecedenceCacheRefreshesAfterTTL(t *testing.T) {
	clock := now
	store := &fakePrecedenceStore{rows: []field_precedence.FieldPrecedence{row("anime", "synopsis", "myanimelist")}}
	var logs bytes.Buffer
	c := NewPrecedenceCache(store, logger.New(logger.LevelDebug, &logs))
	c.Now = func() time.Time { return clock }
	ctx := context.Background()

	assert.Equal(t, []string{"myanimelist"}, c.Get(ctx).For(taxonomy.MediaAnime, FieldSynopsis))
	c.Get(ctx)
	assert.Equal(t, 1, store.reads, "cached within the TTL")

	store.rows = []field_precedence.FieldPrecedence{row("anime", "synopsis", "anilist", "bogus")}
	clock = clock.Add(PrecedenceTTL)
	assert.Equal(t, []string{"anilist"}, c.Get(ctx).For(taxonomy.MediaAnime, FieldSynopsis))
	assert.Equal(t, 2, store.reads)

	// A failed read keeps the last lists, and is retried after the TTL.
	store.err = errors.New("connection refused")
	clock = clock.Add(PrecedenceTTL)
	assert.Equal(t, []string{"anilist"}, c.Get(ctx).For(taxonomy.MediaAnime, FieldSynopsis))
	c.Get(ctx)
	assert.Equal(t, 3, store.reads)

	// The same bad row is warned about once.
	store.err = nil
	clock = clock.Add(PrecedenceTTL)
	c.Get(ctx)
	assert.Equal(t, 1, strings.Count(logs.String(), `unknown source "bogus"`))
	assert.Equal(t, 1, strings.Count(logs.String(), "field_precedence unreadable"))
	assert.NotContains(t, logs.String(), "[item:", "never counted against an item")
}

func TestPrecedenceCacheFirstReadFailingUsesDefaults(t *testing.T) {
	c := NewPrecedenceCache(&fakePrecedenceStore{err: errors.New("no table")}, quietLog())
	assert.Equal(t, DefaultPrecedences(), c.Get(context.Background()))
}

func TestNilPrecedenceIsTheDefaults(t *testing.T) {
	var p Precedences
	assert.Equal(t, Precedence(taxonomy.MediaWork, FieldChapters), p.For(taxonomy.MediaWork, FieldChapters))
}

// The migration seeds field_precedence with exactly the compiled defaults.
func TestMigrationSeedMatchesDefaults(t *testing.T) {
	sql, err := os.ReadFile("../../db/migrations/1797177600005_field_precedence.up.sql")
	require.NoError(t, err)
	tuple := regexp.MustCompile(`\('(\w+)',\s*'(\w+)',\s*'\{([\w,]+)\}'\)`)
	seeded := Precedences{}
	for _, m := range tuple.FindAllStringSubmatch(string(sql), -1) {
		kind := taxonomy.MediaKind(m[1])
		if seeded[kind] == nil {
			seeded[kind] = map[Field][]string{}
		}
		seeded[kind][Field(m[2])] = strings.Split(m[3], ",")
	}
	assert.Equal(t, DefaultPrecedences(), seeded)
}

func TestKnownSourcesCoverTheDefaults(t *testing.T) {
	for kind, fields := range precedence {
		known := map[string]bool{}
		for _, s := range KnownSources(kind) {
			known[s] = true
		}
		for f, list := range fields {
			for _, s := range list {
				assert.True(t, known[s], "%s %s lists %s", kind, f, s)
			}
		}
	}
}
