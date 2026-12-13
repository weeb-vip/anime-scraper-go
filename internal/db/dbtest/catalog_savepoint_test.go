//go:build integration

package dbtest

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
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
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work_character_link"
	animeservice "github.com/weeb-vip/anime-scraper-go/internal/services/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/services/catalogdata"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
	taxonomysvc "github.com/weeb-vip/anime-scraper-go/internal/services/taxonomy"
	workservice "github.com/weeb-vip/anime-scraper-go/internal/services/work"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// catalogReposOn is the catalog's Repos on tx, as app.go builds them.
func catalogReposOn(tx *db.DB) catalog.Repos {
	linkRepo := linkrepo.NewMyanimelistLinkRepository(tx)
	externalIDs := external_id.NewExternalIDRepository(tx)
	return catalog.Repos{
		Data: catalogdata.NewCatalogDataService(externalIDs, source_record.NewSourceRecordRepository(tx), field_provenance.NewFieldProvenanceRepository(tx)),
		Media: &catalog.ServiceMedia{
			Anime: animeservice.NewAnimeService(
				anime.NewAnimeRepository(tx), anime_episode.NewAnimeEpisodeRepository(tx),
				anime_character.NewAnimeCharacterRepository(tx), anime_staff.NewAnimeStaffRepository(tx),
				anime_character_staff_link.NewAnimeCharacterStaffLinkRepository(tx), anime_season.NewAnimeSeasonRepository(tx),
				linkRepo, anime_character_anime_link.NewAnimeCharacterAnimeLinkRepository(tx), externalIDs, animeservice.TxOn(tx)),
			Works: workservice.NewWorkService(work.NewWorkRepository(tx), work_character_link.NewWorkCharacterLinkRepository(tx), linkRepo, externalIDs),
			Links: links.NewLinkService(linkRepo),
		},
		Tagger: taxonomysvc.NewTaxonomyService(taxonomysvc.NewStore(tx)),
	}
}

// catalogTx is catalog.TxOn over the package's database.
func catalogTx() catalog.Tx { return catalog.TxOn(database, catalogReposOn) }

// hookedDB is the test database with before runs ahead of the first
// statement match accepts (on the same connections, so inside a
// transaction too).
func hookedDB(t *testing.T, match func(sql string) bool, before func()) *db.DB {
	t.Helper()
	sqlDB, err := database.DB.DB()
	require.NoError(t, err)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	require.NoError(t, err)
	var once sync.Once
	hook := func(d *gorm.DB) {
		if match(d.Statement.SQL.String()) {
			once.Do(before)
		}
	}
	require.NoError(t, g.Callback().Row().Before("gorm:row").Register("test:hook", hook))
	require.NoError(t, g.Callback().Raw().Before("gorm:raw").Register("test:hook", hook))
	return &db.DB{DB: g}
}

// failFirstSlug makes the first insert into table fail as a url_slug
// collision does when two inserts pick the same free slug.
func failFirstSlug(t *testing.T, table string) {
	t.Helper()
	for _, sql := range []string{
		`CREATE SEQUENCE IF NOT EXISTS test_slug_once`,
		`SELECT setval('test_slug_once', 1, false)`,
		`CREATE OR REPLACE FUNCTION test_fail_first_slug() RETURNS trigger AS $$
		BEGIN
			IF nextval('test_slug_once') = 1 THEN
				RAISE EXCEPTION 'duplicate key value violates unique constraint'
					USING ERRCODE = 'unique_violation', CONSTRAINT = 'IDX_` + table + `_url_slug';
			END IF;
			RETURN NEW;
		END $$ LANGUAGE plpgsql`,
		`CREATE TRIGGER test_fail_first_slug BEFORE INSERT ON "` + table + `" FOR EACH ROW EXECUTE FUNCTION test_fail_first_slug()`,
	} {
		require.NoError(t, database.DB.Exec(sql).Error)
	}
	t.Cleanup(func() {
		require.NoError(t, database.DB.Exec(`DROP TRIGGER IF EXISTS test_fail_first_slug ON "`+table+`"`).Error)
	})
}

// A url_slug collision inside a title's transaction is retried in a
// savepoint, so the title is still created (it used to abort the
// transaction: the retry failed with 25P02).
func TestSlugCollisionInsideCatalogTxStillCreates(t *testing.T) {
	resetCatalog(t)
	failFirstSlug(t, "anime")
	var id string
	err := catalogTx()(ctx(), func(r catalog.Repos) error {
		var err error
		id, err = r.Media.Create(ctx(), taxonomy.MediaAnime, catalog.Seed{TitleEn: ptr("Slug Race")})
		if err != nil {
			return err
		}
		// The transaction is still usable.
		_, err = r.Data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "anilist", SourceID: "1", MediaID: id})
		return err
	})
	require.NoError(t, err)
	assert.Equal(t, "Slug Race", *rawString(t, `SELECT title_en FROM anime WHERE id = ?`, id))
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM external_id`))
}

// Another writer takes a work's mal_id between the MAL scrape's match and
// its insert, inside a title's transaction: the insert's mal_id violation
// is answered in a savepoint and the scrape updates the holder.
func TestMalIDRaceInsideCatalogTxMatchesTheHolder(t *testing.T) {
	resetCatalog(t)
	outside := newWorkService()
	var holder string
	hooked := hookedDB(t, func(sql string) bool { return strings.HasPrefix(sql, `INSERT INTO "work"`) }, func() {
		w, err := outside.Create(ctx(), &work.Work{TitleEn: ptr("Holder"), MalID: ptr(4242)})
		require.NoError(t, err)
		holder = w.ID
	})

	var res *workservice.WorkUpsert
	err := catalog.TxOn(hooked, catalogReposOn)(ctx(), func(r catalog.Repos) error {
		var err error
		res, err = r.Media.(*catalog.ServiceMedia).Works.UpsertFromMyAnimeList(ctx(),
			&work.Work{TitleEn: ptr("Racer"), MalID: ptr(4242)}, "https://myanimelist.net/manga/4242/Racer", nil)
		return err
	})
	require.NoError(t, err)
	require.NotEmpty(t, holder, "the race happened")
	assert.Equal(t, holder, res.Work.ID)
	assert.False(t, res.Created)
	assert.Equal(t, workservice.MatchedByMalID, res.MatchedBy)
	assert.Equal(t, "Racer", *rawString(t, `SELECT title_en FROM work WHERE id = ?`, holder))
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM work`))
}

// ClaimMalID losing the same race inside a transaction names the holder.
func TestClaimMalIDRaceInsideCatalogTxNamesTheHolder(t *testing.T) {
	resetCatalog(t)
	outside := newWorkService()
	mine, err := outside.Create(ctx(), &work.Work{TitleEn: ptr("Mine")})
	require.NoError(t, err)
	var holder string
	hooked := hookedDB(t, func(sql string) bool {
		return strings.HasPrefix(sql, `UPDATE "work" SET "mal_id"`)
	}, func() {
		w, err := outside.Create(ctx(), &work.Work{TitleEn: ptr("Holder"), MalID: ptr(77)})
		require.NoError(t, err)
		holder = w.ID
	})

	var heldBy string
	err = catalog.TxOn(hooked, catalogReposOn)(context.Background(), func(r catalog.Repos) error {
		var err error
		heldBy, err = r.Media.(*catalog.ServiceMedia).Works.ClaimMalID(ctx(), mine.ID, 77)
		return err
	})
	require.NoError(t, err)
	require.NotEmpty(t, holder, "the race happened")
	assert.Equal(t, holder, heldBy)
	assert.Nil(t, rawString(t, `SELECT mal_id::text FROM work WHERE id = ?`, mine.ID))
}
