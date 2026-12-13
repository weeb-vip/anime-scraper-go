package myanimelist

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestURLGeneratorsMatchTheNodeScraper(t *testing.T) {
	anime := AnimeRankingURLs()
	require.Len(t, anime, 500)
	assert.Equal(t, "https://myanimelist.net/topanime.php?limit=50", anime[0])
	assert.Equal(t, "https://myanimelist.net/topanime.php?limit=25000", anime[499])

	manga := MangaRankingURLs(0)
	require.Len(t, manga, 1700)
	assert.Equal(t, "https://myanimelist.net/topmanga.php?limit=0", manga[0])
	assert.Len(t, MangaRankingURLs(3), 3)

	added := NewlyAddedURLs()
	require.Len(t, added, 21)
	assert.Equal(t, "https://myanimelist.net/anime.php?c%5B0%5D=a&c%5B1%5D=d&cv=2&o=9&show=0&w=1", added[0])
	assert.Contains(t, added[20], "show=1000")

	u, err := SeasonalURL("SUMMER_2025")
	require.NoError(t, err)
	assert.Equal(t, "https://myanimelist.net/anime/season/2025/summer", u)
	assert.False(t, IsValidSeasonYear("SUMMER2025"))
	assert.False(t, IsValidSeasonYear("AUTUMN_2025"))

	assert.Equal(t, "https://myanimelist.net/anime/1/x", Absolute("/anime/1/x"))
	assert.Equal(t, "https://myanimelist.net/anime/1/x", StripQuery("https://myanimelist.net/anime/1/x?q=1"))
}
