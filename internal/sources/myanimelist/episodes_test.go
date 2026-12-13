package myanimelist

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
)

const csOnePiece = "https://myanimelist.net/anime/21/One_Piece"

func csEpisodePage(rows, pagination string) string {
	return `<h2>Alternative Titles</h2><div>Synonyms: X</div><table>` + rows + `</table>` + pagination
}

func csEpisodeRow(num, title, aired string) string {
	return `<tr class="episode-list-data"><td class="episode-number">` + num + `</td><td class="episode-title"><a>` + title +
		`</a></td><td class="episode-aired">` + aired + `</td></tr>`
}

func TestEpisodeScraper_RealPage(t *testing.T) {
	h := newCSHarness(map[string]string{
		csOnePiece + "/episode":            "testdata:episodes_21_one_piece.html",
		csOnePiece + "/episode?offset=100": csEpisodePage(csEpisodeRow("101", "Next", "Feb 17, 2002"), `<div class="pagination"><a class="link current">101</a></div>`),
	})
	require.NoError(t, NewEpisodeScraper(h.deps).Handle(context.Background(), progress.Data{"url": csOnePiece, "id": "anime-21", "type": "episodes"}))

	assert.Equal(t, []string{csOnePiece + "/episode", csOnePiece + "/episode?offset=100"}, h.loader.loaded)
	require.Len(t, h.anime.episodes, 101)
	ep := h.anime.episodes[0]
	assert.Equal(t, "anime-21", ep.AnimeID)
	assert.Equal(t, 1, ep.Episode)
	assert.Equal(t, "I'm Luffy! The Man Who's Gonna Be King of the Pirates!", *ep.TitleEn)
	assert.Equal(t, "Ore wa Luffy! Kaizoku Ou ni Naru Otoko Da! (俺はルフィ！海賊王になる男だ！)", *ep.TitleJp)
	assert.Equal(t, time.Date(1999, time.October, 20, 0, 0, 0, 0, time.UTC), *ep.Aired)
	assert.Equal(t, "\n    Synonyms: OP\n  ", *ep.Synopsis)
	assert.Equal(t, 101, h.anime.episodes[100].Episode)
	assert.Nil(t, h.anime.episodes[100].TitleJp)
	assert.Contains(t, h.log.at(logger.LevelDebug), "pagenation exists?: true")
	assert.Empty(t, h.log.at(logger.LevelWarn))
}

func TestEpisodeScraper_Failures(t *testing.T) {
	ctx := context.Background()
	data := progress.Data{"url": csOnePiece, "id": 21}

	t.Run("a failed save fails the item after trying every episode", func(t *testing.T) {
		h := newCSHarness(map[string]string{csOnePiece + "/episode": csEpisodePage(csEpisodeRow("1", "A", "")+csEpisodeRow("2", "B", ""), "")})
		h.anime.episodeErr = errors.New("QueryFailedError: x")
		assert.EqualError(t, NewEpisodeScraper(h.deps).Handle(ctx, data), "QueryFailedError: x")
		assert.Len(t, h.anime.episodes, 2)
		assert.Equal(t, "21", h.anime.episodes[0].AnimeID)
	})

	t.Run("a row that throws saves nothing", func(t *testing.T) {
		h := newCSHarness(map[string]string{csOnePiece + "/episode": csEpisodePage(csEpisodeRow("1", "A", "")+`<tr class="episode-list-data"><td class="episode-number">2</td></tr>`, "")})
		require.Error(t, NewEpisodeScraper(h.deps).Handle(ctx, data))
		assert.Empty(t, h.anime.episodes)
	})

	t.Run("an unreadable episode number fails", func(t *testing.T) {
		h := newCSHarness(map[string]string{csOnePiece + "/episode": csEpisodePage(csEpisodeRow("1.5", "A", ""), "")})
		require.Error(t, NewEpisodeScraper(h.deps).Handle(ctx, data))
	})

	t.Run("no anime id fails when there is something to save", func(t *testing.T) {
		h := newCSHarness(map[string]string{csOnePiece + "/episode": csEpisodePage(csEpisodeRow("1", "A", ""), "")})
		require.Error(t, NewEpisodeScraper(h.deps).Handle(ctx, progress.Data{"url": csOnePiece}))
		assert.Empty(t, h.anime.episodes)
	})

	t.Run("pagination without a current link fails", func(t *testing.T) {
		h := newCSHarness(map[string]string{csOnePiece + "/episode": csEpisodePage(csEpisodeRow("1", "A", ""), `<div class="pagination"><a class="link">1</a></div>`)})
		require.Error(t, NewEpisodeScraper(h.deps).Handle(ctx, data))
		assert.Len(t, h.anime.episodes, 1, "the page's episodes were saved first")
	})

	t.Run("load failure fails the item", func(t *testing.T) {
		h := newCSHarness(nil)
		h.loader.errs[csOnePiece+"/episode"] = errors.New("net::ERR_TIMED_OUT")
		assert.EqualError(t, NewEpisodeScraper(h.deps).Handle(ctx, data), "net::ERR_TIMED_OUT")
	})
}

func TestEpisodeScraper_NoEpisodesAndPartialPage(t *testing.T) {
	h := newCSHarness(map[string]string{csOnePiece + "/episode": `<p>none</p>`})
	h.loader.partial[csOnePiece+"/episode"] = true
	require.NoError(t, NewEpisodeScraper(h.deps).Handle(context.Background(), progress.Data{"url": csOnePiece, "id": 21}))
	assert.Empty(t, h.anime.episodes)
	assert.Equal(t, []string{"Continuing with partial page load for episodes: " + csOnePiece + "/episode"}, h.log.at(logger.LevelWarn))
}

func TestEpisodeScraper_StopsOnAPageItHasSeen(t *testing.T) {
	loop := `<div class="pagination"><a class="link current">1</a><a class="link" href="` + csOnePiece + `/episode">1</a></div>`
	h := newCSHarness(map[string]string{csOnePiece + "/episode": csEpisodePage(csEpisodeRow("1", "A", ""), loop)})
	require.NoError(t, NewEpisodeScraper(h.deps).Handle(context.Background(), progress.Data{"url": csOnePiece, "id": 21}))
	assert.Len(t, h.loader.loaded, 1)
}
