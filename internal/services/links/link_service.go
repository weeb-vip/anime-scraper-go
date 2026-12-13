package links

import (
	"context"

	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
)

type LinkService struct {
	Links linkrepo.Repository
}

func NewLinkService(links linkrepo.Repository) LinkServiceImpl {
	return &LinkService{Links: links}
}

func (s *LinkService) Record(ctx context.Context, in linkrepo.UpsertInput) (*linkrepo.MyanimelistLink, error) {
	return s.Links.Upsert(ctx, in)
}

func (s *LinkService) RecordByLink(ctx context.Context, in linkrepo.UpsertInput) (*linkrepo.MyanimelistLink, error) {
	out, _, err := s.Links.UpsertByLink(ctx, in)
	return out, err
}

func (s *LinkService) Resolve(ctx context.Context, link string) (*linkrepo.Resolved, error) {
	return s.Links.ResolveByLink(ctx, link)
}

func (s *LinkService) LiveMalIDTarget(ctx context.Context, t linkrepo.RecordType, malID int, alive linkrepo.Alive) (string, error) {
	return linkrepo.FirstLive(ctx, s.Links, t, malID, alive)
}

func (s *LinkService) MalIDTargets(ctx context.Context, t linkrepo.RecordType, malID int) ([]linkrepo.Resolved, error) {
	return s.Links.TargetsByMalID(ctx, t, malID)
}

// AnimeURLs ports generateAnimeURLs: getAllNewAnime(days) or getAllAnime.
func (s *LinkService) AnimeURLs(ctx context.Context, onlyNew bool, days int) ([]string, error) {
	var (
		rows []linkrepo.MyanimelistLink
		err  error
	)
	if onlyNew {
		rows, err = s.Links.FindNewAnime(ctx, days)
	} else {
		rows, err = s.Links.FindAllByType(ctx, linkrepo.RecordAnime)
	}
	if err != nil {
		return nil, err
	}
	return urls(rows), nil
}

func (s *LinkService) MangaURLs(ctx context.Context) ([]string, error) {
	rows, err := s.Links.FindAllByType(ctx, linkrepo.RecordManga)
	if err != nil {
		return nil, err
	}
	return urls(rows), nil
}

func (s *LinkService) AnimeURLsForYear(ctx context.Context, year int) ([]string, error) {
	return s.Links.AnimeLinksForYear(ctx, year)
}

func urls(rows []linkrepo.MyanimelistLink) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Link
	}
	return out
}
