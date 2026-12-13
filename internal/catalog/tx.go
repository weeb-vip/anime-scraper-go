package catalog

import (
	"context"

	"github.com/weeb-vip/anime-scraper-go/internal/db"
	animerepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character_anime_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_character_staff_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_episode"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_season"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime_staff"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/field_provenance"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/source_record"
	workrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work_character_link"
	"github.com/weeb-vip/anime-scraper-go/internal/services/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/services/catalogdata"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
	taxonomysvc "github.com/weeb-vip/anime-scraper-go/internal/services/taxonomy"
	"github.com/weeb-vip/anime-scraper-go/internal/services/work"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// Repos are what a title's catalog write goes through, all on one
// transaction: the catalog's tables, our anime and work rows, and the
// tagger.
type Repos struct {
	Data  Data
	Media MediaStore
	// Tagger replaces the merger's tagger inside the transaction; nil
	// keeps the merger's own (which then commits on its own).
	Tagger taxonomy.Tagger
}

// Tx runs fn with Repos on one database transaction: committed when fn
// returns nil, rolled back otherwise. Every write of a title's merge (its
// columns, field_provenance, external_id, source_record, source tags and
// the retag) goes through one, so a title costs one commit and a failure
// leaves nothing half-merged.
type Tx func(ctx context.Context, fn func(r Repos) error) error

// TxOn is the Tx over database: the same services the DI root builds, on
// the transaction. The tagger's own transaction becomes a savepoint in it.
func TxOn(database *db.DB) Tx {
	return func(ctx context.Context, fn func(Repos) error) error {
		return database.Transaction(ctx, func(tx *db.DB) error {
			return fn(reposOn(tx))
		})
	}
}

func reposOn(tx *db.DB) Repos {
	linkRepo := linkrepo.NewMyanimelistLinkRepository(tx)
	externalIDs := external_id.NewExternalIDRepository(tx)
	return Repos{
		Data: catalogdata.NewCatalogDataService(
			externalIDs,
			source_record.NewSourceRecordRepository(tx),
			field_provenance.NewFieldProvenanceRepository(tx),
		),
		Media: &ServiceMedia{
			Anime: anime.NewAnimeService(
				animerepo.NewAnimeRepository(tx),
				anime_episode.NewAnimeEpisodeRepository(tx),
				anime_character.NewAnimeCharacterRepository(tx),
				anime_staff.NewAnimeStaffRepository(tx),
				anime_character_staff_link.NewAnimeCharacterStaffLinkRepository(tx),
				anime_season.NewAnimeSeasonRepository(tx),
				linkRepo,
				anime_character_anime_link.NewAnimeCharacterAnimeLinkRepository(tx),
				externalIDs,
				// Nested in this transaction (a savepoint); the catalog
				// path does not call DeleteCreated.
				anime.TxOn(tx),
			),
			Works: work.NewWorkService(
				workrepo.NewWorkRepository(tx),
				work_character_link.NewWorkCharacterLinkRepository(tx),
				linkRepo,
				externalIDs,
			),
			Links: links.NewLinkService(linkRepo),
		},
		Tagger: taxonomysvc.NewTaxonomyService(taxonomysvc.NewStore(tx)),
	}
}

// inTx runs fn on tx's Repos, or on direct when tx is nil (no transaction:
// tests over fakes, or a caller that has not wired one).
func inTx(ctx context.Context, tx Tx, direct Repos, fn func(r Repos) error) error {
	if tx == nil {
		return fn(direct)
	}
	return tx(ctx, fn)
}

// on is m with its data, rows and tagger on r.
func (m *Merger) on(r Repos) *Merger {
	c := *m
	c.Data, c.Media = r.Data, r.Media
	if c.Tagger != nil && r.Tagger != nil {
		c.Tagger = r.Tagger
	}
	return &c
}
