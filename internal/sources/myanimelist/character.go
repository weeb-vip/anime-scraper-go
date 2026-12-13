package myanimelist

import (
	"context"
	"strconv"

	"github.com/weeb-vip/anime-scraper-go/internal/crawler"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist/parse"
)

// characterScraper fills a character's profile (Japanese name, biography)
// from the character's own page.
type characterScraper struct {
	d *Deps
}

// NewCharacterScraper is the handler for type "character" items:
// {url, characterName, malCharacterId, animeId?}. animeId is absent when a
// manga queued the character; then only the shared row is updated.
func NewCharacterScraper(deps *Deps) crawler.Handler {
	return &characterScraper{d: deps}
}

func (s *characterScraper) Handle(ctx context.Context, data progress.Data) error {
	d := s.d
	url := data.URL()
	animeID := castTruthyString(data["animeId"])
	characterName := data.String("characterName")
	var malCharacterID *int
	if id, ok := data.Int("malCharacterId"); ok && id != 0 {
		malCharacterID = &id
	}

	// A page that would not load fails the item so the crawler retries it,
	// as the Node task did when its page had closed.
	page, err := d.Loader.Load(ctx, url, fetch.Options{})
	if err != nil {
		return err
	}
	if page.Partial {
		d.Log.Warn(ctx, "Continuing with partial page load for character: %s", url)
	}

	profile := parse.ReadCharacterPage(page.Doc, characterName)
	if err := s.save(ctx, animeID, characterName, malCharacterID, profile); err != nil {
		d.Log.Error(ctx, "Error scraping character details for %s: %s", url, err)
		if animeID == "" {
			// The shared row already exists with what the list page gave it.
			return err
		}
		// Still save the basic row, then fail so the profile is retried.
		if _, berr := d.Anime.UpsertCharacter(ctx, animeID, &anime_character.AnimeCharacter{
			AnimeID: &animeID,
			Name:    characterName,
			Role:    "Unknown",
		}); berr != nil {
			return berr
		}
		d.Log.Debug(ctx, "Saved basic character info: %s", characterName)
		return err
	}
	return nil
}

func (s *characterScraper) save(ctx context.Context, animeID, characterName string, malCharacterID *int, profile parse.CharacterPage) error {
	d := s.d
	if malCharacterID != nil {
		if err := d.Anime.UpdateCharacterProfile(ctx, *malCharacterID, anime_character.Profile{
			Title:   profile.Title,
			Summary: profile.Summary,
		}); err != nil {
			return err
		}
	}
	if animeID == "" {
		d.Log.Debug(ctx, "Updated character profile: %s (MAL %s)", characterName, characterMalIDString(malCharacterID))
		return nil
	}

	character, err := d.Anime.UpsertCharacter(ctx, animeID, &anime_character.AnimeCharacter{
		AnimeID: &animeID,
		Name:    characterName,
		Title:   profile.Title,
		// The Node scraper's fallback: the page has no per-anime role.
		Role:    "Main",
		Summary: profile.Summary,
	})
	if err != nil {
		return err
	}
	d.Log.Debug(ctx, "Upserted character profile: %s with ID: %s", character.Name, character.ID)
	return nil
}

func characterMalIDString(id *int) string {
	if id == nil {
		return "null"
	}
	return strconv.Itoa(*id)
}
