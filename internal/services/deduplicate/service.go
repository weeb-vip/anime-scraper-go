// Package deduplicate removes anime that share a title_en, keeping one.
package deduplicate

import (
	"context"
	"sort"

	animerepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	animeservice "github.com/weeb-vip/anime-scraper-go/internal/services/anime"
)

type DeduplicateServiceImpl interface {
	// Deduplicate groups anime by title_en and, in every group of two or
	// more, keeps the earliest by start date (undated last), deletes the
	// kept one's episodes so they are re-scraped clean, and deletes the rest.
	Deduplicate(ctx context.Context) error
}

type DeduplicateService struct {
	Anime animeservice.AnimeServiceImpl
	Log   logger.Logger
}

func NewDeduplicateService(anime animeservice.AnimeServiceImpl, log logger.Logger) DeduplicateServiceImpl {
	return &DeduplicateService{Anime: anime, Log: log}
}

// Deduplicate ports DeduplicateService.deduplicate.
//
// One deliberate difference: Node sorted on `startDate`, which the raw
// getDuplicates rows never carry (the column is start_date), so every
// comparison was 0 and the row kept was whichever Postgres returned first.
// This sorts on the start date the comparator was written for.
func (s *DeduplicateService) Deduplicate(ctx context.Context) error {
	duplicates, err := s.Anime.Duplicates(ctx)
	if err != nil {
		return err
	}

	var order []string
	byName := map[string][]animerepo.Anime{}
	for _, d := range duplicates {
		name := ""
		if d.TitleEn != nil {
			name = *d.TitleEn
		}
		if _, ok := byName[name]; !ok {
			order = append(order, name)
		}
		byName[name] = append(byName[name], d)
	}

	for _, name := range order {
		items := byName[name]
		if len(items) <= 1 {
			continue
		}
		s.info(ctx, "Found %d duplicates for %s", len(items), name)
		sort.SliceStable(items, func(i, j int) bool {
			a, b := items[i].StartDate, items[j].StartDate
			switch {
			case a == nil:
				return false
			case b == nil:
				return true
			}
			return a.Before(*b)
		})
		if err := s.Anime.DeleteEpisodes(ctx, items[0].ID); err != nil {
			return err
		}
		for _, item := range items[1:] {
			s.info(ctx, "Removing duplicate %s with id %s", name, item.ID)
			if err := s.Anime.Delete(ctx, item.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *DeduplicateService) info(ctx context.Context, format string, args ...any) {
	if s.Log != nil {
		s.Log.Info(ctx, format, args...)
	}
}
