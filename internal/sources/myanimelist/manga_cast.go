package myanimelist

import (
	"context"
	"encoding/json"

	"github.com/weeb-vip/anime-scraper-go/internal/crawler"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist/parse"
)

// mangaCastScraper scrapes a manga's characters tab.
//
// The manga counterpart of the anime cast page, minus voice actors. Each
// character goes into the shared anime_character table by MAL character id,
// so Alucard here is the row Hellsing's anime already links to; the work only
// gains a link.
type mangaCastScraper struct {
	d *Deps
}

// NewMangaCastScraper is the handler for type "manga_characters" items:
// {url: <manga page>, id: <work id>}.
func NewMangaCastScraper(deps *Deps) crawler.Handler {
	return &mangaCastScraper{d: deps}
}

func (s *mangaCastScraper) Handle(ctx context.Context, data progress.Data) error {
	d := s.d
	url := data.URL()
	workID := data.IDString()

	if url == "" || workID == "" {
		payload, _ := json.Marshal(data)
		d.Log.Warn(ctx, "Missing url or id for manga character scraping. Data: %s", payload)
		return nil
	}

	page, err := d.Loader.Load(ctx, url+"/characters", fetch.Options{BlockScripts: true})
	if err != nil {
		d.Log.Warn(ctx, "Session error accessing %s/characters: %s", url, err)
		return nil
	}
	if page.Partial {
		d.Log.Warn(ctx, "Continuing with partial page load for characters: %s/characters", url)
	}

	characters := parse.ToMangaCharacters(parse.ReadMangaCharacters(page.Doc))
	if len(characters) == 0 {
		d.Log.Debug(ctx, "No characters found for %s", url)
		return nil
	}

	// Profiles only for characters nothing has filled in yet: one an anime
	// scrape already reached has its profile.
	for _, c := range s.saveCharacters(ctx, workID, characters) {
		d.Queue.Queue(ctx, progress.Data{
			"url":            c.URL,
			"characterName":  c.Name,
			"malCharacterId": c.MalCharacterID,
			"type":           "character",
		})
	}
	return nil
}

// saveCharacters writes one shared row per MAL character id and one work link
// per appearance, and returns the characters still missing a profile.
//
// A character first seen in a manga has no anime, so anime_id stays nil and
// the legacy role column takes the manga role; neither touches a row an anime
// already created.
func (s *mangaCastScraper) saveCharacters(ctx context.Context, workID string, characters []parse.MangaCharacter) []parse.MangaCharacter {
	d := s.d
	var needProfile []parse.MangaCharacter

	for _, c := range characters {
		var image *string
		if c.Image != "" {
			img := c.Image
			image = &img
		}
		saved, err := d.Anime.UpsertCharacterByMalID(ctx, c.MalCharacterID,
			&anime_character.AnimeCharacter{Name: c.Name, Image: image},
			&anime_character.AnimeCharacter{AnimeID: nil, Role: c.Role},
		)
		if err == nil {
			err = d.Works.LinkCharacter(ctx, workID, saved.ID, saved.Name, c.Role)
		}
		if err != nil {
			d.Log.Warn(ctx, "Error saving character %s for work %s: %s", c.Name, workID, err)
			continue
		}

		if mangaString(saved.Title) == "" && mangaString(saved.Summary) == "" {
			needProfile = append(needProfile, c)
		}
	}

	d.Log.Debug(ctx, "Saved %d characters for work %s", len(characters), workID)
	return needProfile
}
