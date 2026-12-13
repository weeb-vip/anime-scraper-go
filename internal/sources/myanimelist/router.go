package myanimelist

import (
	"strings"

	"github.com/weeb-vip/anime-scraper-go/internal/crawler"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
)

// Router sends each queued item to the handler for its kind of page. Adding
// a kind of page is adding a handler here, not changing one.
type Router struct {
	season       crawler.Handler
	animeRanking crawler.Handler
	mangaRanking crawler.Handler
	newlyAdded   crawler.Handler
	anime        crawler.Handler
	cast         crawler.Handler
	episodes     crawler.Handler
	character    crawler.Handler
	person       crawler.Handler
	manga        crawler.Handler
	mangaCast    crawler.Handler
}

// NewRouter builds every handler over deps.
func NewRouter(deps *Deps) *Router {
	return &Router{
		season:       NewSeasonCollector(deps),
		animeRanking: NewRankingCollector(deps, linkrepo.RecordAnime),
		mangaRanking: NewRankingCollector(deps, linkrepo.RecordManga),
		newlyAdded:   NewNewlyAddedCollector(deps),
		anime:        NewAnimePageScraper(deps),
		cast:         NewCastScraper(deps),
		episodes:     NewEpisodeScraper(deps),
		character:    NewCharacterScraper(deps),
		person:       NewPersonScraper(deps),
		manga:        NewMangaPageScraper(deps),
		mangaCast:    NewMangaCastScraper(deps),
	}
}

func (r *Router) Route(kind progress.Kind, data progress.Data) crawler.Handler {
	switch kind {
	case progress.KindSeason:
		return r.season
	case progress.KindListing:
		u := data.URL()
		switch {
		case strings.Contains(u, "/topmanga.php"):
			return r.mangaRanking
		case strings.Contains(u, "/topanime.php"):
			return r.animeRanking
		case strings.Contains(u, "/anime.php"):
			return r.newlyAdded
		}
		return nil
	case progress.KindCast:
		return r.cast
	case progress.KindEpisodes:
		return r.episodes
	case progress.KindCharacter:
		return r.character
	case progress.KindPerson:
		return r.person
	case progress.KindManga:
		return r.manga
	case progress.KindMangaCast:
		return r.mangaCast
	}
	// An anime page, or anything unrecognised -- the Node scraper sent both
	// to scrapeAnimePage.
	return r.anime
}
