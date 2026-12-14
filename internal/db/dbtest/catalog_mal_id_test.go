//go:build integration

package dbtest

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/anilist"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/external_id"
	linkrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/myanimelist_link"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/services/links"
)

// syncAniListOn syncs the fake AniList's FMA:B and One Piece through a
// pipeline whose per-title transaction runs on database (hooked or not),
// logging to the returned buffer.
func syncAniListOn(t *testing.T, tx catalog.Tx) (catalog.Summary, *bytes.Buffer, error) {
	t.Helper()
	logs := &bytes.Buffer{}
	media := &catalog.ServiceMedia{Anime: newAnimeService(), Works: newWorkService(),
		Links: links.NewLinkService(linkrepo.NewMyanimelistLinkRepository(database))}
	p := catalog.NewPipeline(newCatalogData(), media, nil, logger.New(logger.LevelDebug, logs))
	p.Tx = tx
	srv, _ := fakeAniList(t)
	client := anilist.NewClient(anilist.MaxPerMinute, logger.New(logger.LevelError, &bytes.Buffer{}))
	client.Endpoint = srv.URL
	sum, err := p.Syncer(anilist.NewSource(client)).Run(context.Background(), syncBoth)
	return sum, logs, err
}

// Another writer creates the MAL id's anime between the AniList sync's
// match (nothing had that mal_id) and its insert, inside the title's
// transaction: the insert's mal_id violation is answered in a savepoint and
// the record matches the holder by its MAL crossref, as the MAL scrape
// falls back to the holder. Before, the title failed on the unique index.
func TestAniListCreateLosingTheMalIDMatchesTheHolder(t *testing.T) {
	resetCatalog(t)
	outside := anime.NewAnimeRepository(database)
	holders := map[int]string{}
	hooked := hookedDB(t, func(sql string) bool { return strings.HasPrefix(sql, `INSERT INTO "anime"`) }, func() {
		for _, mal := range []int{5114, 21} {
			a, err := outside.Insert(ctx(), &anime.Anime{TitleEn: ptr("holder"), MalID: ptr(mal)})
			require.NoError(t, err)
			holders[mal] = a.ID
		}
	})

	sum, logs, err := syncAniListOn(t, catalog.TxOn(hooked, catalogReposOn))
	require.NoError(t, err)
	require.Len(t, holders, 2, "the race happened")
	assert.Equal(t, 0, sum.Failed, logs.String())
	assert.Equal(t, 0, sum.Created)
	assert.Equal(t, 2, sum.Matched)
	assert.Equal(t, int64(2), rawInt(t, `SELECT count(*) FROM anime`), "no third row")
	for mal, al := range map[int]string{5114: "5114", 21: "21"} {
		assert.Equal(t, holders[mal], *rawString(t, `SELECT media_id::text FROM external_id WHERE source = 'anilist' AND source_id = ?`, al))
		assert.Equal(t, holders[mal], *rawString(t, `SELECT media_id::text FROM external_id WHERE source = 'myanimelist' AND source_id = ?`, al))
	}
}

// The record's MAL crossref was retired (MAL answered the id is gone) but
// an old row still holds that mal_id: the retired id is never matched, so
// the title is created without the mal_id, with a Warn. Before, the title
// failed on the unique index.
func TestAniListCreateWithARetiredMalIDHeldElsewhere(t *testing.T) {
	resetCatalog(t)
	old, err := newAnimeService().Create(ctx(), &anime.Anime{TitleEn: ptr("old FMA:B row"), MalID: ptr(5114)})
	require.NoError(t, err)
	data := newCatalogData()
	_, err = data.LinkExternalID(ctx(), &external_id.ExternalID{MediaKind: "anime", Source: "myanimelist", SourceID: "5114", MediaID: old.ID, MatchedBy: "source"})
	require.NoError(t, err)
	err = data.SoftRetireExternalID(ctx(), "anime", "myanimelist", "5114")
	require.NoError(t, err)

	sum, logs, err := syncAniListOn(t, catalogTx())
	require.NoError(t, err)
	assert.Equal(t, 0, sum.Failed, logs.String())
	assert.Equal(t, 2, sum.Created)
	created := *rawString(t, `SELECT media_id::text FROM external_id WHERE source = 'anilist' AND source_id = '5114'`)
	assert.NotEqual(t, old.ID, created)
	assert.Nil(t, rawString(t, `SELECT mal_id::text FROM anime WHERE id = ?`, created), "created without the mal_id")
	assert.Equal(t, int64(1), rawInt(t, `SELECT count(*) FROM anime WHERE mal_id = 5114`))
	assert.Contains(t, logs.String(), "retired and still the mal_id of anime "+old.ID)
	assert.Contains(t, logs.String(), "WARN")

}
