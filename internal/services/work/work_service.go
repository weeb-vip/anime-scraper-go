package work

import (
	"context"

	workrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work_character_link"
)

type WorkService struct {
	Works          workrepo.Repository
	CharacterLinks work_character_link.Repository
}

func NewWorkService(works workrepo.Repository, characterLinks work_character_link.Repository) WorkServiceImpl {
	return &WorkService{Works: works, CharacterLinks: characterLinks}
}

func (s *WorkService) Upsert(ctx context.Context, w *workrepo.Work) (*workrepo.Work, error) {
	return s.Works.Upsert(ctx, w)
}

func (s *WorkService) FindByMalID(ctx context.Context, malID int) (*workrepo.Work, error) {
	return s.Works.FindByMalID(ctx, malID)
}

func (s *WorkService) FindByID(ctx context.Context, id string) (*workrepo.Work, error) {
	return s.Works.FindByID(ctx, id)
}

func (s *WorkService) LinkCharacter(ctx context.Context, workID, characterID, characterName, role string) error {
	if role == "" {
		role = "Unknown"
	}
	_, err := s.CharacterLinks.Upsert(ctx, &work_character_link.WorkCharacterLink{
		WorkID:        workID,
		CharacterID:   characterID,
		CharacterName: characterName,
		Role:          role,
	})
	return err
}

func (s *WorkService) Create(ctx context.Context, w *workrepo.Work) (*workrepo.Work, error) {
	return s.Works.Insert(ctx, w)
}

func (s *WorkService) UpdateFields(ctx context.Context, id string, cols map[string]any) error {
	return s.Works.UpdateColumns(ctx, id, cols)
}
