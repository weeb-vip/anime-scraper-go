package myanimelist

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"

	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
)

const csEdURL = "https://myanimelist.net/character/11/Edward_Elric"

func csEdData() progress.Data {
	return progress.Data{
		"url":            csEdURL,
		"animeId":        "anime-1",
		"characterName":  "Elric, Edward",
		"malCharacterId": 11,
		"type":           "character",
	}
}

func TestCharacterScraper_SavesProfileAndRow(t *testing.T) {
	h := newCSHarness(map[string]string{csEdURL: "testdata:character_11_edward_elric.html"})
	require.NoError(t, NewCharacterScraper(h.deps).Handle(context.Background(), csEdData()))

	title := "エドワード・エルリック"
	summary := "Age: 15-16 (series), 18 (movie, end of the series)"
	assert.Equal(t, []csProfile{{11, anime_character.Profile{Title: &title, Summary: &summary}}}, h.anime.profiles)
	animeID := "anime-1"
	assert.Equal(t, []anime_character.AnimeCharacter{{
		AnimeID: &animeID, Name: "Elric, Edward", Title: &title, Role: "Main", Summary: &summary,
	}}, h.anime.characters)
	assert.Empty(t, h.log.at(logger.LevelWarn))
	assert.Equal(t, fetch.RenderUnset, h.loader.opts[0].Render, "left to MAL's profile")
}

func TestCharacterScraper_FromMangaOnlyUpdatesProfile(t *testing.T) {
	h := newCSHarness(map[string]string{csEdURL: "testdata:character_11_edward_elric.html"})
	data := csEdData()
	delete(data, "animeId")
	require.NoError(t, NewCharacterScraper(h.deps).Handle(context.Background(), data))
	assert.Len(t, h.anime.profiles, 1)
	assert.Empty(t, h.anime.characters)
	assert.Contains(t, h.log.at(logger.LevelDebug), "Updated character profile: Elric, Edward (MAL 11)")
}

func TestCharacterScraper_NoMalIDSkipsProfile(t *testing.T) {
	h := newCSHarness(map[string]string{csEdURL: `<h2 class="normal_header">Edward Elric (エド)</h2>bio`})
	data := csEdData()
	data["malCharacterId"] = nil
	require.NoError(t, NewCharacterScraper(h.deps).Handle(context.Background(), data))
	assert.Empty(t, h.anime.profiles)
	require.Len(t, h.anime.characters, 1)
	assert.Equal(t, "エド", *h.anime.characters[0].Title)
}

// characterRetry.spec: "a character page that fails still saves the basic
// row, then fails the task".
func TestCharacterScraper_FailureSavesBasicRowThenFails(t *testing.T) {
	h := newCSHarness(map[string]string{csEdURL: `<p>nothing</p>`})
	h.anime.profileErr = errors.New("QueryFailedError: deadlock detected")

	err := NewCharacterScraper(h.deps).Handle(context.Background(), csEdData())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "deadlock")

	animeID := "anime-1"
	assert.Equal(t, []anime_character.AnimeCharacter{{AnimeID: &animeID, Name: "Elric, Edward", Role: "Unknown"}}, h.anime.characters)
	assert.Equal(t, []string{"Error scraping character details for " + csEdURL + ": QueryFailedError: deadlock detected"}, h.log.at(logger.LevelError))
	assert.Contains(t, h.log.at(logger.LevelDebug), "Saved basic character info: Elric, Edward")
}

func TestCharacterScraper_FailureFromMangaFailsWithoutBasicRow(t *testing.T) {
	h := newCSHarness(map[string]string{csEdURL: `<p>nothing</p>`})
	h.anime.profileErr = errors.New("boom")
	data := csEdData()
	delete(data, "animeId")
	require.EqualError(t, NewCharacterScraper(h.deps).Handle(context.Background(), data), "boom")
	assert.Empty(t, h.anime.characters)
}

// characterRetry.spec: "fail when the page closed before they started, so
// the cluster retries them" -- here, a page that would not load.
func TestCharacterAndPersonScrapers_LoadFailureFailsTheItem(t *testing.T) {
	for name, handler := range map[string]func(*Deps) interface {
		Handle(context.Context, progress.Data) error
	}{
		"character": func(d *Deps) interface {
			Handle(context.Context, progress.Data) error
		} {
			return NewCharacterScraper(d)
		},
		"voice actor": func(d *Deps) interface {
			Handle(context.Context, progress.Data) error
		} {
			return NewPersonScraper(d)
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newCSHarness(nil)
			h.loader.errs[csEdURL] = errors.New("Navigation timeout of 30000 ms exceeded")
			err := handler(h.deps).Handle(context.Background(), progress.Data{"url": csEdURL, "characterName": "x", "givenName": "a", "familyName": "b"})
			assert.EqualError(t, err, "Navigation timeout of 30000 ms exceeded")
			assert.Empty(t, h.anime.characters)
			assert.Empty(t, h.anime.staff)
		})
	}
}

func TestCharacterScraper_PartialPageWarns(t *testing.T) {
	h := newCSHarness(map[string]string{csEdURL: `<h2 class="normal_header">Elric, Edward</h2>`})
	h.loader.partial[csEdURL] = true
	require.NoError(t, NewCharacterScraper(h.deps).Handle(context.Background(), csEdData()))
	assert.Equal(t, []string{"Continuing with partial page load for character: " + csEdURL}, h.log.at(logger.LevelWarn))
}
