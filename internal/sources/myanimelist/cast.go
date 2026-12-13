package myanimelist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/weeb-vip/anime-scraper-go/internal/crawler"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_staff"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist/parse"
)

// castScraper scrapes an anime's "Characters & Staff" tab: the per-anime
// character rows, their link to the shared character, the voice actors and
// their links, then queues every character and voice actor page.
type castScraper struct {
	d *Deps
}

// NewCastScraper is the handler for type "characters_staff" items:
// {url: <anime page>, id: <anime id>}.
func NewCastScraper(deps *Deps) crawler.Handler {
	return &castScraper{d: deps}
}

type castCharacterLink struct {
	url, name string
}

type castStaffLink struct {
	url, givenName, familyName string
}

func (s *castScraper) Handle(ctx context.Context, data progress.Data) error {
	d := s.d
	url := data.URL()
	animeID := castTruthyString(data["id"])

	if url == "" || animeID == "" {
		payload, _ := json.Marshal(data)
		d.Log.Warn(ctx, "Missing url or id for character/staff scraping. Data: %s", payload)
		return nil
	}

	page, err := d.Loader.Load(ctx, url+"/characters", fetch.Options{})
	if err != nil {
		switch {
		case errors.Is(err, ErrRestricted), ctx.Err() != nil:
			// The Node scraper clicked through the interstitial and carried
			// on; backing off and retrying the item is the equivalent.
			return err
		case errors.Is(err, fetch.ErrNotFound):
			// The Node scraper loaded the 404 page and found no tables.
			d.Log.Debug(ctx, "No character/staff data found for %s", url)
			return nil
		}
		d.Log.Warn(ctx, "Session error accessing %s/characters: %s", url, err)
		return nil
	}
	if page.Partial {
		d.Log.Warn(ctx, "Continuing with partial page load for characters: %s/characters", url)
	}

	cast := parse.ReadCast(page.Doc)
	if len(cast) == 0 {
		d.Log.Debug(ctx, "No character/staff data found for %s", url)
		return nil
	}

	var characterLinks []castCharacterLink
	var staffLinks []castStaffLink
	for _, c := range cast {
		chars, staff, err := s.saveCharacter(ctx, animeID, c)
		characterLinks = append(characterLinks, chars...)
		staffLinks = append(staffLinks, staff...)
		if err != nil {
			d.Log.Warn(ctx, "Error scraping character/staff block: %s", err)
		}
	}

	if len(characterLinks) > 0 {
		d.Log.Debug(ctx, "Queuing %d character detail scraping tasks", len(characterLinks))
		for _, l := range characterLinks {
			var malCharacterID any
			if id := parse.MalCharacterIDFromURL(l.url); id != 0 {
				malCharacterID = id
			}
			d.Queue.Queue(ctx, progress.Data{
				"url":            l.url,
				"animeId":        animeID,
				"characterName":  l.name,
				"malCharacterId": malCharacterID,
				"type":           "character",
			})
		}
	}

	if len(staffLinks) > 0 {
		d.Log.Debug(ctx, "Queuing %d voice actor detail scraping tasks", len(staffLinks))
		// The crawler's tracker queues a voice actor once per run, however
		// many cast lists name them.
		for _, l := range staffLinks {
			d.Queue.Queue(ctx, progress.Data{
				"url":        l.url,
				"givenName":  l.givenName,
				"familyName": l.familyName,
				"type":       "voice_actor",
			})
		}
	}
	return nil
}

// saveCharacter writes one character table: the legacy per-anime row, its
// link to the shared character, and each voice actor with their link to the
// character. It returns the pages to queue, gathered as it goes, so a table
// that fails part way still queues what it read before failing.
func (s *castScraper) saveCharacter(ctx context.Context, animeID string, c parse.CastCharacter) ([]castCharacterLink, []castStaffLink, error) {
	d := s.d
	var characterLinks []castCharacterLink
	var staffLinks []castStaffLink

	name := castOr(c.Name, "Unknown")
	role := castOr(c.Role, "Unknown")
	characterURL := Absolute(c.Href)
	if characterURL != "" {
		characterLinks = append(characterLinks, castCharacterLink{url: characterURL, name: name})
	}

	character, err := d.Anime.UpsertCharacter(ctx, animeID, &anime_character.AnimeCharacter{
		AnimeID: &animeID,
		Name:    name,
		Image:   castPtr(c.Image),
		Role:    role,
	})
	if err != nil {
		return characterLinks, staffLinks, err
	}
	d.Log.Debug(ctx, "Upserted character: %s with ID: %s", character.Name, character.ID)

	// The shared character row and this anime's link to it. The legacy row
	// above stays the one voice actors hang off: anime-api reads it.
	var malCharacterID *int
	if id := parse.MalCharacterIDFromURL(characterURL); id != 0 {
		malCharacterID = &id
	}
	if _, err := d.Anime.LinkCharacterToAnime(ctx, animeID, character, malCharacterID, role); err != nil {
		d.Log.Warn(ctx, "Could not link character %s to anime %s: %s", name, animeID, err)
	}

	for _, va := range c.VoiceActors {
		family, given := parse.SplitStaffName(va.Name)
		if href := Absolute(va.Href); href != "" {
			staffLinks = append(staffLinks, castStaffLink{url: href, givenName: given, familyName: family})
		}

		staff, err := d.Anime.UpsertStaff(ctx, &anime_staff.AnimeStaff{
			GivenName:  given,
			FamilyName: family,
			Image:      castPtr(va.Image),
			Language:   castPtr(va.Language),
		})
		if err != nil {
			return characterLinks, staffLinks, err
		}
		d.Log.Debug(ctx, "Upserted voice actor: %s %s", staff.GivenName, staff.FamilyName)

		if err := d.Anime.LinkCharacterToStaff(ctx, character.ID, staff.ID, name, given, family); err != nil {
			return characterLinks, staffLinks, err
		}
	}
	return characterLinks, staffLinks, nil
}

// castTruthyString is the Node scraper's `v ? v.toString() : ""` (0, false and "" are empty).
func castTruthyString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		if !x {
			return ""
		}
	case int:
		if x == 0 {
			return ""
		}
	case int64:
		if x == 0 {
			return ""
		}
	case float64:
		if x == 0 {
			return ""
		}
	}
	return fmt.Sprint(v)
}

func castOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// castPtr is `s || null`.
func castPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
