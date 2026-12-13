package parse

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReadCharacterPageMatchesNode(t *testing.T) {
	var golden struct {
		CharacterName string
		Title         *string
		Summary       *string
	}
	castLoadGolden(t, "character_11_edward_elric.golden.json", &golden)

	got := ReadCharacterPage(castLoadFixture(t, "character_11_edward_elric.html"), golden.CharacterName)
	assert.Equal(t, golden.Title, got.Title)
	assert.Equal(t, golden.Summary, got.Summary)
	assert.Equal(t, "エドワード・エルリック", castOrEmpty(got.Title))
}

func TestReadCharacterPage(t *testing.T) {
	str := func(s string) *string { return &s }
	tests := []struct {
		name          string
		body          string
		characterName string
		title         *string
		summary       *string
	}{
		{
			name:          "header names the character as the cast list did",
			body:          `<h2 class="normal_header">Elric, Edward</h2>Bio here<br>`,
			characterName: "Elric, Edward",
			summary:       str("Bio here"),
		},
		{
			name:          "no Japanese name in the header",
			body:          `<h2 class="normal_header">Edward Elric</h2><br>  Text after an element  <br>`,
			characterName: "Elric, Edward",
			summary:       str("Text after an element"),
		},
		{
			name:          "only the first bracketed part counts",
			body:          `<h2 class="normal_header">A (B (C))</h2>x`,
			characterName: "A",
			title:         str("B"),
			summary:       str("x"),
		},
		{
			name:          "no biography",
			body:          `<h2 class="normal_header">Edward Elric (エド)</h2>No biography written.`,
			characterName: "Elric, Edward",
			title:         str("エド"),
		},
		{
			name:          "nothing after the header is an empty summary",
			body:          `<div><h2 class="normal_header">Edward Elric (エド)</h2></div>`,
			characterName: "Elric, Edward",
			title:         str("エド"),
			summary:       str(""),
		},
		{
			name:          "falls back to the h1 title",
			body:          `<h1 class="title-name"><strong>Edward (Ed)</strong></h1> h1 text`,
			characterName: "Elric, Edward",
			title:         str("Ed"),
			summary:       str("h1 text"),
		},
		{
			name:          "an empty h2 still anchors the summary but not the name",
			body:          `<h1 class="title-name">Ed (エド)</h1><h2 class="normal_header"></h2>after h2`,
			characterName: "Elric, Edward",
			title:         str("エド"),
			summary:       str("after h2"),
		},
		{
			name:          "no header at all",
			body:          `<p>nothing</p>`,
			characterName: "Elric, Edward",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ReadCharacterPage(castDoc(t, tt.body), tt.characterName)
			assert.Equal(t, tt.title, got.Title)
			assert.Equal(t, tt.summary, got.Summary)
		})
	}
}
