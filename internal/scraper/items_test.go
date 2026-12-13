package scraper

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
)

func TestParseItemSpec(t *testing.T) {
	spec, err := ParseItemSpec("https://myanimelist.net/anime/1/Cowboy_Bebop")
	require.NoError(t, err)
	assert.Equal(t, progress.KindAnime, spec.Kind)
	assert.Empty(t, spec.Data.Type())

	spec, err = ParseItemSpec(`{"kind":"person","url":"https://myanimelist.net/people/118/Romi_Park","givenName":"Romi","familyName":"Park"}`)
	require.NoError(t, err)
	assert.Equal(t, progress.KindPerson, spec.Kind)
	assert.Equal(t, "voice_actor", spec.Data.Type())
	_, hasKind := spec.Data["kind"]
	assert.False(t, hasKind)

	_, err = ParseItemSpec(`{"kind":"cast","url":"https://myanimelist.net/anime/1/x"}`)
	assert.ErrorContains(t, err, "needs the id")

	_, err = ParseItemSpec("https://example.com/anime/1")
	assert.ErrorContains(t, err, "not a myanimelist.net URL")

	_, err = ParseItemSpec("https://myanimelist.net/topanime.php")
	assert.ErrorContains(t, err, "cannot run a listing page on its own")

	_, err = ParseItemSpec("{nope")
	assert.ErrorContains(t, err, "not valid JSON")
}
