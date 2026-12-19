package myanimelist

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"

	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
)

const csKamiyaURL = "https://myanimelist.net/people/118/Hiroshi_Kamiya"

func csKamiyaData() progress.Data {
	return progress.Data{"url": csKamiyaURL, "givenName": "Hiroshi", "familyName": "Kamiya", "type": "voice_actor"}
}

func TestPersonScraper_SavesDetails(t *testing.T) {
	h := newCSHarness(map[string]string{csKamiyaURL: "testdata:person_118_hiroshi_kamiya.html"})
	require.NoError(t, NewPersonScraper(h.deps).Handle(context.Background(), csKamiyaData()))

	require.Len(t, h.anime.staff, 1)
	s := h.anime.staff[0]
	assert.Equal(t, "Hiroshi", s.GivenName)
	assert.Equal(t, "Kamiya", s.FamilyName)
	assert.Equal(t, "https://cdn.myanimelist.net/images/voiceactors/1/66163.jpg", *s.Image)
	assert.Equal(t, "Jan 28, 1975", *s.Birthday)
	assert.Equal(t, "Matsudo, Chiba Prefecture, Japan", *s.BirthPlace)
	assert.Equal(t, "A", *s.BloodType)
	assert.Nil(t, s.Hobbies)
	assert.Nil(t, s.Language, "the people page does not touch the language the cast list set")
	require.NotNil(t, s.Summary)
	assert.Contains(t, *s.Summary, "Kamiya Hiroshi went to Aoni Juku")
	assert.Contains(t, h.log.at(logger.LevelDebug), "Upserted voice actor: Hiroshi Kamiya")
	assert.Empty(t, h.log.at(logger.LevelWarn))
	assert.Equal(t, fetch.RenderUnset, h.loader.opts[0].Render, "left to MAL's profile")
}

func TestPersonScraper_SaveErrorFailsTheItem(t *testing.T) {
	h := newCSHarness(map[string]string{csKamiyaURL: `<p></p>`})
	h.anime.staffErr = errors.New("QueryFailedError: boom")
	assert.EqualError(t, NewPersonScraper(h.deps).Handle(context.Background(), csKamiyaData()), "QueryFailedError: boom")
}

func TestPersonScraper_PartialPageWarnsAndSaves(t *testing.T) {
	h := newCSHarness(map[string]string{csKamiyaURL: `<p></p>`})
	h.loader.partial[csKamiyaURL] = true
	require.NoError(t, NewPersonScraper(h.deps).Handle(context.Background(), csKamiyaData()))
	assert.Equal(t, []string{"Continuing with partial page load for voice actor: " + csKamiyaURL}, h.log.at(logger.LevelWarn))
	assert.Len(t, h.anime.staff, 1)
}
