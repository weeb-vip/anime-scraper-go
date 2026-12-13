package myanimelist

import (
	"context"
	"errors"

	"github.com/weeb-vip/anime-scraper-go/internal/crawler"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_episode"
	"github.com/weeb-vip/anime-scraper-go/internal/fetch"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist/parse"
)

// episodeScraper saves an anime's episode list, following its pagination.
type episodeScraper struct {
	d *Deps
}

// NewEpisodeScraper is the handler for type "episodes" items:
// {url: <anime page>, id: <anime id>}.
func NewEpisodeScraper(deps *Deps) crawler.Handler {
	return &episodeScraper{d: deps}
}

func (s *episodeScraper) Handle(ctx context.Context, data progress.Data) error {
	animeID := data.IDString()
	pageURL := data.URL() + "/episode"
	seen := map[string]bool{}

	for pageURL != "" && !seen[pageURL] {
		seen[pageURL] = true
		next, err := s.scrapePage(ctx, animeID, pageURL)
		if err != nil {
			return err
		}
		pageURL = next
	}
	return nil
}

// scrapePage saves one page of the list and returns the next page's URL, or
// "" on the last.
func (s *episodeScraper) scrapePage(ctx context.Context, animeID, pageURL string) (string, error) {
	d := s.d
	d.Log.Debug(ctx, "Collecting anime on page %s", pageURL)

	page, err := d.Loader.Load(ctx, pageURL, fetch.Options{})
	if err != nil {
		return "", err
	}
	if page.Partial {
		d.Log.Warn(ctx, "Continuing with partial page load for episodes: %s", pageURL)
	}

	paginated := parse.HasEpisodePagination(page.Doc)
	d.Log.Debug(ctx, "pagenation exists?: %t", paginated)

	episodes, err := parse.ReadEpisodes(page.Doc)
	if err != nil {
		return "", err
	}
	// Every episode is tried, as Promise.all did; the first failure fails
	// the page.
	var firstErr error
	for _, ep := range episodes {
		if err := s.save(ctx, animeID, ep); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return "", firstErr
	}

	if !paginated {
		return "", nil
	}
	href, err := parse.NextEpisodePage(page.Doc)
	if err != nil {
		return "", err
	}
	return Absolute(href), nil
}

func (s *episodeScraper) save(ctx context.Context, animeID string, ep parse.Episode) error {
	if ep.Title == nil {
		return errors.New("Cannot read properties of null (reading 'replace')")
	}
	if animeID == "" {
		return errors.New("Cannot read properties of undefined (reading 'toString')")
	}
	number, err := parse.EpisodeNumber(ep.Number)
	if err != nil {
		return err
	}
	synopsis := ep.Synopsis
	_, err = s.d.Anime.UpsertEpisode(ctx, animeID, &anime_episode.AnimeEpisode{
		AnimeID:  animeID,
		Episode:  number,
		TitleEn:  ep.Title,
		TitleJp:  ep.TitleJp,
		Aired:    ep.Aired,
		Synopsis: &synopsis,
	})
	return err
}
