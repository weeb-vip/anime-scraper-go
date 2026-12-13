// Package taxonomy is the tag taxonomy service: it records what each source
// says about a title's tags, queues source tags nobody has mapped yet, keeps
// media_tag derived (through the retag_* SQL functions), and loads the seed
// tag list. It implements taxonomy.Tagger and taxonomy.Admin.
package taxonomy

import (
	"context"

	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy/seed"
)

type TaxonomyServiceImpl interface {
	taxonomy.Tagger
	taxonomy.Admin
	// RetagAll is Retag, returning how many titles were re-derived.
	RetagAll(ctx context.Context) (int, error)
	// LoadSeed loads the embedded tags.yaml: see Load.
	LoadSeed(ctx context.Context) (LoadResult, error)
	// Load inserts the file's tags, parents and aliases that the database
	// does not have yet. Rows already there are never changed: edits made
	// in the admin panel win. Idempotent. The file is validated first.
	Load(ctx context.Context, f seed.File) (LoadResult, error)
}

// LoadResult counts what a seed load inserted.
type LoadResult struct {
	Tags    int // new tags
	Parents int // parents linked on new tags
	Aliases int // new aliases to tags
	Ignored int // new ignored aliases
	// Retagged is how many titles were re-derived because one of their
	// source tags just got an alias.
	Retagged int
}

type TaxonomyService struct {
	store Store
}

var (
	_ taxonomy.Tagger = (*TaxonomyService)(nil)
	_ taxonomy.Admin  = (*TaxonomyService)(nil)
)

func NewTaxonomyService(store Store) TaxonomyServiceImpl {
	return &TaxonomyService{store: store}
}
