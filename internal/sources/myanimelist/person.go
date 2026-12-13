package myanimelist

import (
	"context"

	"github.com/weeb-vip/anime-scraper-go/internal/crawler"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_staff"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist/parse"
)

// personScraper fills a voice actor's details from their people page.
type personScraper struct {
	d *Deps
}

// NewPersonScraper is the handler for type "voice_actor" items:
// {url, givenName, familyName}. The staff row is keyed on the two names, as
// the cast list wrote them.
func NewPersonScraper(deps *Deps) crawler.Handler {
	return &personScraper{d: deps}
}

func (s *personScraper) Handle(ctx context.Context, data progress.Data) error {
	d := s.d
	url := data.URL()

	// A page that would not load fails the item so the crawler retries it.
	page, err := d.Loader.Load(ctx, url, fetch.Options{})
	if err != nil {
		return err
	}
	if page.Partial {
		d.Log.Warn(ctx, "Continuing with partial page load for voice actor: %s", url)
	}

	p := parse.ReadPerson(page.Doc)
	staff, err := d.Anime.UpsertStaff(ctx, &anime_staff.AnimeStaff{
		GivenName:  data.String("givenName"),
		FamilyName: data.String("familyName"),
		Image:      p.Image,
		Birthday:   p.Birthday,
		BirthPlace: p.BirthPlace,
		BloodType:  p.BloodType,
		Hobbies:    p.Hobbies,
		Summary:    p.Summary,
	})
	if err != nil {
		return err
	}
	d.Log.Debug(ctx, "Upserted voice actor: %s %s", staff.GivenName, staff.FamilyName)
	return nil
}
