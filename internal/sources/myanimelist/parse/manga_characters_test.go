package parse

import (
	"reflect"
	"testing"
)

// hellsing-characters.html is MAL's /manga/267/Hellsing/characters trimmed to
// the character list. Hellsing because its characters are also in two anime
// (Hellsing, Hellsing Ultimate): the case the shared character row is for.

const alucardImage = "https://cdn.myanimelist.net/r/42x62/images/characters/15/74607.jpg?s=47c3d0a9a44852f8fe971601ae85a20d"

func TestReadMangaCharacters(t *testing.T) {
	raw := ReadMangaCharacters(mangaFixture(t, "hellsing-characters.html"))

	t.Run("reads every character on the page", func(t *testing.T) {
		if len(raw) != 35 {
			t.Fatalf("got %d characters, want 35", len(raw))
		}
	})

	t.Run("reads name, link, image and role from one entry", func(t *testing.T) {
		want := RawMangaCharacter{
			Name:  "Alucard",
			Href:  "https://myanimelist.net/character/601/Alucard",
			Image: alucardImage,
			Role:  "Main",
		}
		if raw[0] != want {
			t.Errorf("raw[0] = %#v, want %#v", raw[0], want)
		}
	})

	t.Run(`keeps MAL's "Family, Given" names whole`, func(t *testing.T) {
		names := map[string]bool{}
		for _, r := range raw {
			names[r.Name] = true
		}
		for _, n := range []string{"Victoria, Seras", "Fairbrook Wingates Hellsing, Integra"} {
			if !names[n] {
				t.Errorf("missing %q", n)
			}
		}
	})

	t.Run("reads Main and Supporting roles", func(t *testing.T) {
		count := map[string]int{}
		for _, r := range raw {
			count[r.Role]++
		}
		if count["Main"] != 4 || count["Supporting"] != 31 {
			t.Errorf("roles = %v, want 4 Main and 31 Supporting", count)
		}
	})

	t.Run("returns nothing on a page with no character list", func(t *testing.T) {
		got := ReadMangaCharacters(mangaHTML(t, `<div id="content"><p>No characters</p></div>`))
		if len(got) != 0 {
			t.Errorf("got %v", got)
		}
	})
}

func TestReadMangaCharacters_Fallbacks(t *testing.T) {
	doc := mangaHTML(t, `
	<table class="js-manga-character-table"><tr>
		<td><a href="/character/9/Nine"><img src="plain.jpg"></a></td>
		<td><div class="spaceit_pad"><h3 class="h3_character_name">  Nine
			Lives </h3></div></td>
	</tr></table>`)
	got := ReadMangaCharacters(doc)
	// No anchor around the name: any character link; no data-src: src; no
	// role: "" (null).
	want := []RawMangaCharacter{{Name: "Nine Lives", Href: "/character/9/Nine", Image: "plain.jpg", Role: ""}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestToMangaCharacters(t *testing.T) {
	t.Run("keys every character on its MAL character id", func(t *testing.T) {
		characters := ToMangaCharacters(ReadMangaCharacters(mangaFixture(t, "hellsing-characters.html")))
		if len(characters) != 35 {
			t.Fatalf("got %d, want 35", len(characters))
		}
		want := MangaCharacter{
			MalCharacterID: 601,
			Name:           "Alucard",
			URL:            "https://myanimelist.net/character/601/Alucard",
			Image:          alucardImage,
			Role:           "Main",
		}
		if characters[0] != want {
			t.Errorf("characters[0] = %#v, want %#v", characters[0], want)
		}
		ids := map[int]bool{}
		for _, c := range characters {
			ids[c.MalCharacterID] = true
		}
		if len(ids) != 35 {
			t.Errorf("%d distinct ids, want 35", len(ids))
		}
	})

	cases := []struct {
		name string
		raw  []RawMangaCharacter
		want []MangaCharacter
	}{
		{
			name: "drops rows it cannot key, rather than writing them by name",
			raw: []RawMangaCharacter{
				{Name: "No Link", Role: "Main"},
				{Name: "Bad Link", Href: "https://myanimelist.net/people/1/x", Role: "Main"},
				{Href: "https://myanimelist.net/character/9/x", Role: "Main"},
			},
			want: []MangaCharacter{},
		},
		{
			name: "keeps the first of a repeated id and defaults a missing role",
			raw: []RawMangaCharacter{
				{Name: "Alucard", Href: "https://myanimelist.net/character/601/Alucard"},
				{Name: "Alucard", Href: "https://myanimelist.net/character/601/Alucard", Role: "Main"},
			},
			want: []MangaCharacter{{MalCharacterID: 601, Name: "Alucard", URL: "https://myanimelist.net/character/601/Alucard", Role: "Unknown"}},
		},
		{
			name: "strips the query from the URL",
			raw:  []RawMangaCharacter{{Name: "Pip", Href: "https://myanimelist.net/character/612/Pip?x=1", Role: "Supporting"}},
			want: []MangaCharacter{{MalCharacterID: 612, Name: "Pip", URL: "https://myanimelist.net/character/612/Pip", Role: "Supporting"}},
		},
		{name: "nil", raw: nil, want: []MangaCharacter{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ToMangaCharacters(tc.raw); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestMalCharacterIDFromURL(t *testing.T) {
	cases := map[string]int{
		"https://myanimelist.net/character/624/Seras_Victoria": 624,
		"https://myanimelist.net/people/1/x":                   0,
		"":                                                     0,
	}
	for in, want := range cases {
		if got := MalCharacterIDFromURL(in); got != want {
			t.Errorf("MalCharacterIDFromURL(%q) = %d, want %d", in, got, want)
		}
	}
}
