//go:build integration

package dbtest

import (
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/field_precedence"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/services/fieldprecedence"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// The migration seeds the defaults; an admin's row overrides one field
// through the cache, and running the seed again leaves that row alone.
func TestFieldPrecedenceSeedAndOverride(t *testing.T) {
	svc := fieldprecedence.NewFieldPrecedenceService(field_precedence.NewFieldPrecedenceRepository(database))
	t.Cleanup(func() {
		require.NoError(t, database.DB.Exec(`UPDATE field_precedence SET sources = '{anilist,myanimelist,kitsu}', updated_by = 'seed' WHERE media_kind = 'anime' AND field = 'synopsis'`).Error)
	})

	rows, err := svc.All(ctx())
	require.NoError(t, err)
	assert.Len(t, rows, 19)
	resolved, problems := catalog.ResolvePrecedences(rows)
	assert.Empty(t, problems)
	assert.Equal(t, catalog.DefaultPrecedences(), resolved, "the seed is the defaults")
	defaults := catalog.Precedences{}
	for _, r := range rows {
		kind := taxonomy.MediaKind(r.MediaKind)
		if defaults[kind] == nil {
			defaults[kind] = map[catalog.Field][]string{}
		}
		defaults[kind][catalog.Field(r.Field)] = r.DefaultSources
	}
	assert.Equal(t, catalog.DefaultPrecedences(), defaults, "default_sources (after every migration) is precedence.go")

	require.NoError(t, database.DB.Exec(`UPDATE field_precedence SET sources = '{myanimelist,anilist}', updated_by = 'admin@example.com' WHERE media_kind = 'anime' AND field = 'synopsis'`).Error)
	got, err := catalog.NewPrecedenceCache(svc, logger.New(logger.LevelError, io.Discard)).Get(ctx())
	require.NoError(t, err)
	assert.Equal(t, []string{"myanimelist", "anilist"}, got.For(taxonomy.MediaAnime, catalog.FieldSynopsis))

	// The seed is idempotent and never overwrites an admin's row.
	up, err := os.ReadFile("../../../db/migrations/1797177600005_field_precedence.up.sql")
	require.NoError(t, err)
	require.NoError(t, database.DB.Exec(string(up)).Error)
	assert.Equal(t, "admin@example.com", *rawString(t, `SELECT updated_by FROM field_precedence WHERE media_kind = 'anime' AND field = 'synopsis'`))

	// locked_by is there for scraper-api.
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'field_provenance' AND column_name = 'locked_by'`))

	// An empty list is refused by the table.
	assert.Error(t, database.DB.Exec(`UPDATE field_precedence SET sources = '{}' WHERE media_kind = 'anime' AND field = 'title_en'`).Error)
}
