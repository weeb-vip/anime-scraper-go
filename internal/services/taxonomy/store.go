package taxonomy

import (
	"context"

	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/media_source_tag"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/media_tag"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/tag"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/tag_alias"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/unmapped_tag"
)

// Repos are the taxonomy tables' repositories, all on one transaction.
type Repos struct {
	Tags       tag.Repository
	Aliases    tag_alias.Repository
	Unmapped   unmapped_tag.Repository
	SourceTags media_source_tag.Repository
	MediaTags  media_tag.Repository
}

// Store runs a unit of work over Repos in one transaction.
type Store interface {
	InTx(ctx context.Context, fn func(r Repos) error) error
}

type dbStore struct {
	db *db.DB
}

// NewStore is the Store over the database: each InTx is a transaction.
func NewStore(database *db.DB) Store {
	return &dbStore{db: database}
}

func reposOn(d *db.DB) Repos {
	return Repos{
		Tags:       tag.NewTagRepository(d),
		Aliases:    tag_alias.NewTagAliasRepository(d),
		Unmapped:   unmapped_tag.NewUnmappedTagRepository(d),
		SourceTags: media_source_tag.NewMediaSourceTagRepository(d),
		MediaTags:  media_tag.NewMediaTagRepository(d),
	}
}

func (s *dbStore) InTx(ctx context.Context, fn func(r Repos) error) error {
	return s.db.Transaction(ctx, func(tx *db.DB) error {
		return fn(reposOn(tx))
	})
}
