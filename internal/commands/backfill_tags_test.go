package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	animerepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/types"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/services/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// genreAnime serves rows by keyset paging, like the repository.
type genreAnime struct {
	anime.AnimeServiceImpl
	rows  []animerepo.Anime
	pages []string // afterID of each call
}

func (g *genreAnime) WithGenresAfter(_ context.Context, afterID string, limit int) ([]animerepo.Anime, error) {
	g.pages = append(g.pages, afterID)
	var out []animerepo.Anime
	for _, r := range g.rows {
		if r.ID > afterID && len(out) < limit {
			out = append(out, r)
		}
	}
	return out, nil
}

type taggerCall struct {
	kind taxonomy.MediaKind
	id   string
	src  string
	tags []taxonomy.SourceTag
}

type recordingTagger struct {
	calls  []taggerCall
	failOn string
}

func (r *recordingTagger) SetSourceTags(_ context.Context, kind taxonomy.MediaKind, id, src string, tags []taxonomy.SourceTag) error {
	r.calls = append(r.calls, taggerCall{kind, id, src, tags})
	if id == r.failOn {
		return errors.New("db down")
	}
	return nil
}

func runBackfill(t *testing.T, an *genreAnime, tagger taxonomy.Tagger, args ...string) (string, int) {
	t.Helper()
	var logs bytes.Buffer
	newAppHook = func(context.Context) (*app, error) {
		return &app{
			log:   logger.NewWithClock(logger.LevelDebug, &logs, time.Now),
			anime: an,
			tags:  tagger,
		}, nil
	}
	exitCode = 0
	t.Cleanup(func() { newAppHook = nil; exitCode = 0 })
	code := Execute(append([]string{"backfill-tags"}, args...))
	return logs.String(), code
}

func genreRows() []animerepo.Anime {
	return []animerepo.Anime{
		{ID: "a1", Genres: types.JSONList{"Action", "Adventure", "Drama", "Fantasy"}},
		{ID: "a2", Genres: types.JSONList{"Shounen Ai", " sci-fi "}},
		{ID: "a3", Genres: types.JSONList{}}, // unreadable JSON reads as empty
		{ID: "a4", Genres: types.JSONList{"Shounen Ai", "Dementia"}},
	}
}

func mal(key, name string) taxonomy.SourceTag {
	return taxonomy.SourceTag{Source: "myanimelist", Key: key, Name: name}
}

func TestBackfillTags_RecordsEveryAnime(t *testing.T) {
	an := &genreAnime{rows: genreRows()}
	tagger := &recordingTagger{}
	logs, code := runBackfill(t, an, tagger)
	require.Equal(t, 0, code, logs)

	assert.Equal(t, []taggerCall{
		{taxonomy.MediaAnime, "a1", "myanimelist", []taxonomy.SourceTag{
			mal("anime:1", "Action"), mal("anime:2", "Adventure"), mal("anime:8", "Drama"), mal("anime:10", "Fantasy")}},
		{taxonomy.MediaAnime, "a2", "myanimelist", []taxonomy.SourceTag{
			mal("shounen ai", "Shounen Ai"), mal("anime:24", "sci-fi")}},
		{taxonomy.MediaAnime, "a4", "myanimelist", []taxonomy.SourceTag{
			mal("shounen ai", "Shounen Ai"), mal("dementia", "Dementia")}},
	}, tagger.calls)
	assert.Contains(t, logs, "Recorded 8 MyAnimeList tags on 3 anime (1 skipped with no readable genres, 0 failed)")
	assert.Contains(t, logs, "2 genre names are not in the MAL genre index")
	assert.Contains(t, logs, "  Shounen Ai: 2")
	assert.Contains(t, logs, "  Dementia: 1")
}

func TestBackfillTags_DryRunWritesNothing(t *testing.T) {
	tagger := &recordingTagger{}
	logs, code := runBackfill(t, &genreAnime{rows: genreRows()}, tagger, "--dry-run")
	require.Equal(t, 0, code, logs)
	assert.Empty(t, tagger.calls)
	assert.Contains(t, logs, "Would record 8 MyAnimeList tags on 3 anime")

	// A dry run needs no Tagger at all.
	logs, code = runBackfill(t, &genreAnime{rows: genreRows()}, nil, "--dry-run")
	require.Equal(t, 0, code, logs)
	assert.Contains(t, logs, "Would record 8 MyAnimeList tags on 3 anime")
}

func TestBackfillTags_NoTaggerIsAnError(t *testing.T) {
	an := &genreAnime{rows: genreRows()}
	_, code := runBackfill(t, an, nil)
	assert.NotEqual(t, 0, code)
	assert.Empty(t, an.pages, "nothing read without a Tagger")
}

func TestBackfillTags_LimitAndPaging(t *testing.T) {
	var rows []animerepo.Anime
	for i := 0; i < 1203; i++ {
		rows = append(rows, animerepo.Anime{ID: fmt.Sprintf("id%05d", i), Genres: types.JSONList{"Action"}})
	}
	an := &genreAnime{rows: rows}
	tagger := &recordingTagger{}
	_, code := runBackfill(t, an, tagger)
	require.Equal(t, 0, code)
	assert.Len(t, tagger.calls, 1203)
	assert.Equal(t, []string{"", "id00499", "id00999", "id01202"}, an.pages)

	an = &genreAnime{rows: rows}
	tagger = &recordingTagger{}
	_, code = runBackfill(t, an, tagger, "--limit", "502")
	require.Equal(t, 0, code)
	assert.Len(t, tagger.calls, 502)
	assert.Equal(t, []string{"", "id00499"}, an.pages)
}

func TestBackfillTags_FailureWarnsAndContinues(t *testing.T) {
	tagger := &recordingTagger{failOn: "a2"}
	logs, code := runBackfill(t, &genreAnime{rows: genreRows()}, tagger)
	assert.NotEqual(t, 0, code)
	assert.Len(t, tagger.calls, 3, "the anime after the failure is still tagged")
	assert.Contains(t, logs, "WARN")
	assert.Contains(t, logs, "Could not record MyAnimeList tags for anime a2: db down")
	assert.Contains(t, logs, "Recorded 6 MyAnimeList tags on 2 anime (1 skipped with no readable genres, 1 failed)")
}
