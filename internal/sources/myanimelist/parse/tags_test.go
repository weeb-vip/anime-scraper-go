package parse

import (
	"reflect"
	"testing"

	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

func malTags(kind string, pairs ...string) []taxonomy.SourceTag {
	out := []taxonomy.SourceTag{}
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, taxonomy.SourceTag{Source: "myanimelist", Key: kind + ":" + pairs[i], Name: pairs[i+1]})
	}
	return out
}

func TestReadSourceTags_Fixtures(t *testing.T) {
	cases := []struct {
		fixture string
		want    []taxonomy.SourceTag
	}{
		{"anime-5114-fmab.html", malTags("anime",
			"1", "Action", "2", "Adventure", "8", "Drama", "10", "Fantasy", // genres
			"38", "Military", // theme
			"27", "Shounen", // demographic
		)},
		{"manga-2-berserk.html", malTags("manga",
			"1", "Action", "2", "Adventure", "46", "Award Winning", "8", "Drama", "10", "Fantasy", "14", "Horror",
			"58", "Gore", "38", "Military", "40", "Psychological",
			"41", "Seinen",
		)},
		{"manga-267-hellsing.html", malTags("manga",
			"1", "Action", "14", "Horror", "37", "Supernatural",
			"50", "Adult Cast", "58", "Gore", "32", "Vampire",
			"41", "Seinen",
		)},
	}
	for _, c := range cases {
		t.Run(c.fixture, func(t *testing.T) {
			got := ReadSourceTags(animeFixture(t, c.fixture))
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("tags =\n%+v\nwant\n%+v", got, c.want)
			}
		})
	}
}

// The tags are read beside the Genres list, not instead of it: anime.genres
// is still written as before.
func TestReadSourceTags_FmabGenresUnchanged(t *testing.T) {
	p, err := ReadAnimePage(animeFixture(t, "anime-5114-fmab.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p.Genres, []string{"Action", "Adventure", "Drama", "Fantasy"}) {
		t.Errorf("genres = %q", p.Genres)
	}
}

func TestReadSourceTags_Markup(t *testing.T) {
	wrap := func(body string) string {
		return `<div id="content"><table><tr><td>` + body + `</td></tr></table></div>`
	}
	got := ReadSourceTags(animeHTML(t, wrap(`
		<div class="spaceit_pad"><span class="dark_text">Genre:</span>
			<a href="https://myanimelist.net/anime/genre/22/Romance" title="Romance">  RomanceRomance </a>,
			<a href="/anime/genre/22/Romance">Romance</a>,
			<a href="/anime/genre/9/Ecchi" title="Ecchi"></a>,
			<a href="/anime/producer/1/Studio">Studio</a>,
			<a href="/anime/genre/123abc">Bad</a>
		</div>
		<div class="spaceit_pad"><span class="dark_text">Explicit Genres:</span>
			<a href="/anime/genre/12/Hentai">Hentai</a>
		</div>`)))
	want := malTags("anime", "22", "Romance", "9", "Ecchi", "12", "Hentai")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("tags = %+v, want %+v", got, want)
	}

	if got := ReadSourceTags(animeHTML(t, wrap(`<div class="spaceit_pad"><span>Type:</span> TV</div>`))); got == nil || len(got) != 0 {
		t.Errorf("no genres = %#v, want empty non-nil", got)
	}
}
