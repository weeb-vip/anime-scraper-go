//go:build integration

package dbtest

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	migrations "github.com/weeb-vip/anime-scraper-go/db"
)

func upFiles(t *testing.T) []string {
	dir := filepath.Join("..", "..", "..", "db", "migrations")
	var files []string
	require.NoError(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if strings.HasSuffix(p, ".up.sql") {
			files = append(files, p)
		}
		return err
	}))
	sort.Strings(files)
	require.NotEmpty(t, files)
	return files
}

// Re-running every up migration over the finished schema must change nothing
// and fail nowhere: that is what makes them safe on the TypeORM-built
// production database.
func TestMigrationsAreIdempotent(t *testing.T) {
	require.NoError(t, migrations.MigrateUpWith(cfg), "second MigrateUp is a no-op")

	before := schemaFingerprint(t)
	for _, f := range upFiles(t) {
		sql, err := os.ReadFile(f)
		require.NoError(t, err)
		require.NoError(t, database.DB.Exec(string(sql)).Error, f)
	}
	assert.Equal(t, before, schemaFingerprint(t))
}

const retagFunctions = `SELECT count(*) FROM pg_proc WHERE pronamespace = 'public'::regnamespace
	AND proname IN ('retag_media', 'retag_media_rows', 'retag_source_key', 'retag_all')`

func TestMigrateDownAndUpAgain(t *testing.T) {
	require.NoError(t, migrations.MigrateDownWith(cfg))
	assert.Equal(t, int64(0), rawInt(t, `SELECT count(*) FROM information_schema.tables
		WHERE table_schema = 'public' AND table_name IN ('anime','work','myanimelist_link','anime_character')`))
	assert.Equal(t, int64(0), rawInt(t, retagFunctions))
	require.NoError(t, migrations.MigrateUpWith(cfg))
	assert.Equal(t, int64(4), rawInt(t, retagFunctions))
	assert.Equal(t, int64(4), rawInt(t, `SELECT count(*) FROM information_schema.tables
		WHERE table_schema = 'public' AND table_name IN ('anime','work','myanimelist_link','anime_character')`))
}

func TestSchemaMatchesTypeORM(t *testing.T) {
	cols := map[string]string{}
	rows, err := database.DB.Raw(`SELECT table_name || '.' || column_name, data_type || ':' || is_nullable
		FROM information_schema.columns WHERE table_schema = 'public'`).Rows()
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var k, v string
		require.NoError(t, rows.Scan(&k, &v))
		cols[k] = v
	}
	want := map[string]string{
		"anime.id":                                     "uuid:NO",
		"anime.type":                                   "character varying:NO",
		"anime.genres":                                 "text:YES",
		"anime.start_date":                             "timestamp with time zone:YES",
		"anime.created_at":                             "timestamp without time zone:NO",
		"anime.mal_id":                                 "integer:YES",
		"anime.url_slug":                               "character varying:YES",
		"anime.source_work_id":                         "uuid:YES",
		"anime.season_number":                          "integer:YES",
		"myanimelist_link.id":                          "integer:NO",
		"myanimelist_link.anime_id":                    "character varying:YES",
		"myanimelist_link.record_id":                   "character varying:YES",
		"anime_character.anime_id":                     "character varying:YES",
		"anime_character.mal_character_id":             "integer:YES",
		"anime_character.image":                        "character varying:YES",
		"anime_episodes.aired":                         "timestamp with time zone:YES",
		"anime_episodes.title_jp":                      "character varying:YES",
		"anime_staff.language":                         "character varying:YES",
		"anime_seasons.status":                         "USER-DEFINED:NO",
		"work.score":                                   "double precision:YES",
		"work.title_en":                                "text:YES",
		"work.title_romaji":                            "text:YES",
		"work.created_at":                              "timestamp with time zone:NO",
		"work_character_link.role":                     "character varying:NO",
		"anime_character_anime_link.role":              "character varying:NO",
		"anime_character_staff_link.staff_family_name": "character varying:NO",
	}
	for k, v := range want {
		assert.Equal(t, v, cols[k], k)
	}
	_, hasSeason := cols["anime.season"]
	assert.False(t, hasSeason)
	_, hasEpCreated := cols["anime_episodes.created_at"]
	assert.False(t, hasEpCreated)
}

func schemaFingerprint(t *testing.T) string {
	var parts []string
	for _, q := range []string{
		`SELECT table_name || '.' || column_name || ':' || data_type || ':' || is_nullable || ':' || coalesce(column_default, '')
		 FROM information_schema.columns WHERE table_schema = 'public' ORDER BY 1`,
		`SELECT indexname || ':' || indexdef FROM pg_indexes WHERE schemaname = 'public' ORDER BY 1`,
		`SELECT tgname || ':' || tgrelid::regclass::text FROM pg_trigger WHERE NOT tgisinternal ORDER BY 1`,
		`SELECT conname FROM pg_constraint ORDER BY 1`,
		`SELECT p.proname || '(' || pg_get_function_identity_arguments(p.oid) || '):' || md5(p.prosrc)
		 FROM pg_proc p WHERE p.pronamespace = 'public'::regnamespace ORDER BY 1`,
	} {
		rows, err := database.DB.Raw(q).Rows()
		require.NoError(t, err)
		for rows.Next() {
			var s string
			require.NoError(t, rows.Scan(&s))
			parts = append(parts, s)
		}
		rows.Close()
	}
	return strings.Join(parts, "\n")
}
