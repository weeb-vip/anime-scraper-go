package parse

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The *.golden.json files next to the cast_, character_, person_ and
// episodes_ fixtures are what the Node scraper's own extraction code returned
// for those pages, run in Chrome.

func castLoadFixture(t *testing.T, name string) *goquery.Document {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	require.NoError(t, err)
	defer f.Close()
	doc, err := goquery.NewDocumentFromReader(f)
	require.NoError(t, err)
	return doc
}

func castLoadGolden(t *testing.T, name string, v any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, v))
}

func castDoc(t *testing.T, body string) *goquery.Document {
	t.Helper()
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(body))
	require.NoError(t, err)
	return doc
}

// castHref resolves a link as anchor.href did, for comparing with the golden
// file (the handler does this with myanimelist.Absolute).
func castHref(href string) string {
	if href == "" {
		return ""
	}
	base, _ := url.Parse("https://myanimelist.net/")
	ref, err := url.Parse(href)
	if err != nil {
		return href
	}
	return base.ResolveReference(ref).String()
}

func castOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func TestReadCastMatchesNode(t *testing.T) {
	type goldenVA struct {
		Name, Language, Link, Image *string
	}
	type goldenCharacter struct {
		CharacterName, Role, Image, CharacterLink *string
		VoiceActors                               []goldenVA
	}
	var golden []goldenCharacter
	castLoadGolden(t, "cast_5114_fmab.golden.json", &golden)

	got := ReadCast(castLoadFixture(t, "cast_5114_fmab.html"))
	require.Len(t, got, len(golden))
	for i, want := range golden {
		c := got[i]
		assert.Equal(t, castOrEmpty(want.CharacterName), c.Name, "character %d name", i)
		assert.Equal(t, castOrEmpty(want.Role), c.Role, "character %d role", i)
		assert.Equal(t, castOrEmpty(want.Image), c.Image, "character %d image", i)
		assert.Equal(t, castOrEmpty(want.CharacterLink), castHref(c.Href), "character %d link", i)
		require.Len(t, c.VoiceActors, len(want.VoiceActors), "character %d voice actors", i)
		for j, wva := range want.VoiceActors {
			va := c.VoiceActors[j]
			assert.Equal(t, castOrEmpty(wva.Name), va.Name)
			assert.Equal(t, castOrEmpty(wva.Language), va.Language)
			assert.Equal(t, castOrEmpty(wva.Link), castHref(va.Href))
			assert.Equal(t, castOrEmpty(wva.Image), va.Image)
		}
	}

	// Spot checks, so a regenerated golden file cannot hide a regression.
	assert.Equal(t, "Elric, Edward", got[1].Name)
	assert.Equal(t, "Main", got[1].Role) // "Main&nbsp;" trimmed as JS trims
	assert.Equal(t, "https://myanimelist.net/people/7763/Istv%C3%A1n_Bar%C3%A1th", castHref(got[0].VoiceActors[4].Href))
	assert.Empty(t, got[3].VoiceActors)
}

func TestReadCastOutsideContainerAndMissingParts(t *testing.T) {
	doc := castDoc(t, `
<table class="js-anime-character-table"><tr><td><h3 class="h3_character_name">Outside</h3></td></tr></table>
<div class="anime-character-container js-anime-character-container">
<table class="js-anime-character-table"><tr>
  <td><div class="picSurround"></div></td>
  <td><div>a</div><div>b</div><div class="spaceit_pad"><h3 class="h3_character_name"> Nameless link </h3></div></td>
  <td><table><tr class="js-anime-character-va-lang"><td><div class="spaceit_pad"></div></td></tr></table></td>
</tr></table>
</div>`)
	got := ReadCast(doc)
	require.Len(t, got, 1)
	assert.Equal(t, CastCharacter{
		Name:        "Nameless link",
		VoiceActors: []CastVoiceActor{{}},
	}, got[0])
}

func TestSplitStaffName(t *testing.T) {
	tests := []struct {
		name, family, given string
	}{
		{"Park, Romi", "Park", "Romi"},
		{"Kugimiya, Rie", "Kugimiya", "Rie"},
		{"Mononym", "Mononym", "Unknown"},
		{"", "Unknown Unknown", "Unknown"},
		{"A, B, C", "A", "B"},
		{", Given", "Unknown", "Given"},
		{"Family,  ", "Family", "Unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			family, given := SplitStaffName(tt.name)
			assert.Equal(t, tt.family, family)
			assert.Equal(t, tt.given, given)
		})
	}
}
