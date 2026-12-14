// Package fieldprecedence is the business logic over field_precedence: the
// admin-edited source order per kind and merge field. The scraper only
// reads it (catalog.PrecedenceCache); scraper-api writes it.
package fieldprecedence

import (
	"context"

	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/field_precedence"
)

type FieldPrecedenceServiceImpl interface {
	// All is every stored list.
	All(ctx context.Context) ([]field_precedence.FieldPrecedence, error)
}

type FieldPrecedenceService struct {
	Repo field_precedence.Repository
}

func NewFieldPrecedenceService(repo field_precedence.Repository) FieldPrecedenceServiceImpl {
	return &FieldPrecedenceService{Repo: repo}
}

func (s *FieldPrecedenceService) All(ctx context.Context) ([]field_precedence.FieldPrecedence, error) {
	return s.Repo.All(ctx)
}
