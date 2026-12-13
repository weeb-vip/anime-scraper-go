// Package work is the business logic over the work tables.
package work

import (
	"context"

	workrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
)

type WorkServiceImpl interface {
	Upsert(ctx context.Context, w *workrepo.Work) (*workrepo.Work, error)
	FindByMalID(ctx context.Context, malID int) (*workrepo.Work, error)
	FindByID(ctx context.Context, id string) (*workrepo.Work, error)
	// Create inserts a new work with a fresh id (no mal_id matching: the
	// catalog merge has already looked).
	Create(ctx context.Context, w *workrepo.Work) (*workrepo.Work, error)
	// UpdateFields sets exactly cols (column name to value) on the work.
	UpdateFields(ctx context.Context, id string, cols map[string]any) error
	// LinkCharacter records that a shared character appears in the work.
	// An empty role is stored as "Unknown".
	LinkCharacter(ctx context.Context, workID, characterID, characterName, role string) error
}
