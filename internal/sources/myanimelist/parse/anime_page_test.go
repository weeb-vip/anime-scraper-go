package parse

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"
)

// animeFixture parses testdata/name. The anime, season, ranking and "just
// added" fixtures are MAL as served in December 2026, with <script> and
// <style> stripped (and the season page cut to three titles per list).
func animeFixture(t *testing.T, name string) *goquery.Document {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	doc, err := goquery.NewDocumentFromReader(f)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func animeHTML(t *testing.T, markup string) *goquery.Document {
	t.Helper()
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(markup))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func strVal(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func intVal(p *int) int {
	if p == nil {
		return -1
	}
	return *p
}

func utc(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func TestReadAnimePage_FMAB(t *testing.T) {
	p, err := ReadAnimePage(animeFixture(t, "anime-5114-fmab.html"))
	if err != nil {
		t.Fatal(err)
	}

	checks := []struct{ name, got, want string }{
		{"title_en", strVal(p.TitleEn), "Fullmetal Alchemist: Brotherhood"},
		{"title_jp", strVal(p.TitleJp), "鋼の錬金術師 FULLMETAL ALCHEMIST"},
		{"type", strVal(p.Type), "TV"},
		{"status", strVal(p.Status), "Finished Airing"},
		{"duration", strVal(p.Duration), "24 min. per ep."},
		{"broadcast", strVal(p.Broadcast), "Sundays at 17:00 (JST)"},
		{"source", strVal(p.Source), "Manga"},
		{"rating", strVal(p.Rating), "9.11"},
		{"anidbid", strVal(p.AnidbID), "6107"},
		{"rank content", strVal(p.RankContent), "#2"},
		// The cover is lazy-loaded (data-src only), so og:image stands in.
		{"image_url", strVal(p.ImageURL), "https://cdn.myanimelist.net/images/anime/1208/94745.jpg"},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.name, c.got, c.want)
		}
	}
	if intVal(p.Episodes) != 64 {
		t.Errorf("episodes = %d, want 64", intVal(p.Episodes))
	}
	if intVal(p.Ranking) != 2 {
		t.Errorf("ranking = %d, want 2", intVal(p.Ranking))
	}
	if p.StartDate == nil || !p.StartDate.Equal(utc(2009, time.April, 5)) {
		t.Errorf("start = %v, want 2009-04-05", p.StartDate)
	}
	if p.EndDate == nil || !p.EndDate.Equal(utc(2010, time.July, 4)) {
		t.Errorf("end = %v, want 2010-07-04", p.EndDate)
	}
	if p.Synopsis == nil || !strings.HasPrefix(*p.Synopsis, "After a horrific alchemy experiment") {
		t.Errorf("synopsis = %q", strVal(p.Synopsis))
	}

	// Node split these on ',' without trimming the items.
	if want := []string{"Hagane no Renkinjutsushi: Fullmetal Alchemist", " Fullmetal Alchemist (2009)", " FMA", " FMAB"}; !reflect.DeepEqual(p.TitleSynonyms, want) {
		t.Errorf("synonyms = %q, want %q", p.TitleSynonyms, want)
	}
	if want := []string{"Funimation", "       Aniplex of America"}; !reflect.DeepEqual(p.Licensors, want) {
		t.Errorf("licensors = %q, want %q", p.Licensors, want)
	}
	if want := []string{"Bones"}; !reflect.DeepEqual(p.Studios, want) {
		t.Errorf("studios = %q, want %q", p.Studios, want)
	}
	// Genres are trimmed and de-doubled ("ActionAction").
	if want := []string{"Action", "Adventure", "Drama", "Fantasy"}; !reflect.DeepEqual(p.Genres, want) {
		t.Errorf("genres = %q, want %q", p.Genres, want)
	}

	// Rows without a span (the cast list's role rows) land on "undefined",
	// as they did in Node.
	if _, ok := p.Sidebar["undefined"]; !ok {
		t.Errorf("sidebar has no \"undefined\" key: %v", p.Sidebar)
	}
	if got := p.Sidebar["premiered"]; got != "Spring 2009" {
		t.Errorf("sidebar premiered = %q", got)
	}
}

func TestReadAnimeSidebar_Keys(t *testing.T) {
	doc := animeHTML(t, `<div id="content"><table><tr><td>
		<div class="spaceit_pad"><span class="dark_text">English:</span> Foo English: Bar </div>
		<div class="spaceit_pad">no span here</div>
		<div class="spaceit_pad"><span></span> empty span </div>
		<div class="spaceit_pad"><span>Studios:</span> A, B</div>
		<div class="spaceit_pad"><span>Studios:</span> C</div>
	</td></tr></table></div>`)
	res := ReadAnimeSidebar(doc)
	want := map[string]string{
		// Only the first occurrence of the span text is removed.
		"english": "Foo English: Bar",
		// An empty span reads as falsy: key "undefined", text kept. It also
		// overwrote the span-less row before it.
		"undefined": "empty span",
		// Later rows win.
		"studios": "C",
	}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("res = %#v, want %#v", res, want)
	}
}

func TestReadAnimePage_TitleFallbacks(t *testing.T) {
	t.Run("header stands in for english", func(t *testing.T) {
		doc := animeHTML(t, `<h1 class="title-name h1_bold_none"><strong>Header Title</strong></h1>`)
		p, err := ReadAnimePage(doc)
		if err != nil {
			t.Fatal(err)
		}
		if strVal(p.TitleEn) != "Header Title" || p.TitleJp != nil {
			t.Errorf("titles = %q / %q", strVal(p.TitleEn), strVal(p.TitleJp))
		}
		// No row at all: genres is still an (empty) list, the rest nil.
		if p.Genres == nil || len(p.Genres) != 0 {
			t.Errorf("genres = %#v, want empty list", p.Genres)
		}
		if p.TitleSynonyms != nil || p.Licensors != nil || p.Studios != nil || p.StartDate != nil {
			t.Errorf("expected nil lists and dates, got %+v", p)
		}
	})
	t.Run("no title is an error", func(t *testing.T) {
		_, err := ReadAnimePage(animeHTML(t, `<p>nothing</p>`))
		if !errors.Is(err, ErrNoTitle) {
			t.Errorf("err = %v, want ErrNoTitle", err)
		}
	})
	t.Run("japanese alone is enough", func(t *testing.T) {
		doc := animeHTML(t, `<div id="content"><table><tr><td><div class="spaceit_pad"><span>Japanese:</span> 名前</div></td></tr></table></div>`)
		p, err := ReadAnimePage(doc)
		if err != nil {
			t.Fatal(err)
		}
		if p.TitleEn != nil || strVal(p.TitleJp) != "名前" {
			t.Errorf("titles = %q / %q", strVal(p.TitleEn), strVal(p.TitleJp))
		}
	})
}

func TestReadAnidbID(t *testing.T) {
	cases := []struct {
		name, links string
		want        string
		wantErr     bool
	}{
		{"aid last", `<a href="https://anidb.net/perl-bin/animedb.pl?show=anime&amp;aid=6107">AniDB</a>`, "6107", false},
		// Node's reducer kept only the last parameter.
		{"aid first is lost", `<a href="https://anidb.net/anime/?aid=6107&amp;show=anime">AniDB</a>`, "<nil>", false},
		{"first anidb link wins", `<a href="https://ann.example/x">ANN</a><a href="https://anidb.net/a?aid=1">a</a><a href="https://anidb.net/b?aid=2">b</a>`, "1", false},
		{"no anidb link", `<a href="https://ann.example/x?aid=9">ANN</a>`, "<nil>", false},
		{"anidb link without a query fails", `<a href="https://anidb.net/anime/6107">AniDB</a>`, "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			doc := animeHTML(t, `<div class="external_links">`+c.links+`</div>`)
			got, err := readAnidbID(doc)
			if c.wantErr {
				if err == nil {
					t.Fatalf("want an error, got %q", strVal(got))
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if strVal(got) != c.want {
				t.Errorf("aid = %q, want %q", strVal(got), c.want)
			}
		})
	}
}

func TestReadAnimeImage(t *testing.T) {
	og := `<meta property="og:image" content="https://cdn/og.jpg">`
	cases := []struct{ name, markup, want string }{
		{"src", `<div class="leftside"><img src="https://cdn/a.jpg"></div>` + og, "https://cdn/a.jpg"},
		{"lazy, no src", `<div class="leftside"><img data-src="https://cdn/a.jpg"></div>` + og, "https://cdn/og.jpg"},
		{"empty src is kept", `<div class="leftside"><img src=""></div>` + og, ""},
		{"nothing", `<p></p>`, "<nil>"},
	}
	for _, c := range cases {
		if got := strVal(readAnimeImage(animeHTML(t, c.markup))); got != c.want {
			t.Errorf("%s: image = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestReadAnimeGenres(t *testing.T) {
	got := readAnimeGenres("\n  ActionAction,   Sci-FiSci-Fi, Comedy Drama, Drama")
	// Unequal halves are kept whole; an odd length (Node's null) is dropped.
	want := []string{"Action", "Sci-Fi", "Comedy Drama"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("genres = %q, want %q", got, want)
	}
}

func TestAnimeParseInt(t *testing.T) {
	cases := map[string]int{"64": 64, "  12 eps": 12, "-3": -3, "1,000": 1, "Unknown": -1, "": -1}
	for in, want := range cases {
		if got := intVal(animeParseInt(in)); got != want {
			t.Errorf("parseInt(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestParseAired(t *testing.T) {
	type tc struct {
		aired      string
		present    bool
		start, end *time.Time
	}
	d := func(y int, m time.Month, day int) *time.Time { t := utc(y, m, day); return &t }
	cases := []tc{
		{"Apr 5, 2009 to Jul 4, 2010", true, d(2009, 4, 5), d(2010, 7, 4)},
		{"Apr 5, 2009", true, d(2009, 4, 5), nil},
		{"Apr 5, 2009 to ?", true, d(2009, 4, 5), nil},
		{"2025 to ?", true, d(2025, 1, 1), nil},
		{"2025", true, d(2025, 1, 1), nil},
		{"Oct 2025", true, d(2025, 10, 1), nil},
		{"Oct 2025 to ?", true, d(2025, 10, 1), nil},
		{"Not available", true, nil, nil},
		{"not available", true, nil, nil},
		{"", false, nil, nil},
		{"?", true, nil, nil},
		// Day validated against the month, as date-fns did.
		{"Feb 30, 2025", true, nil, nil},
		{"Feb 29, 2024", true, d(2024, 2, 29), nil},
		// Case-insensitive month; full month names fail ("Apr" then "il").
		{"apr 5, 2009", true, d(2009, 4, 5), nil},
		{"April 5, 2009", true, nil, nil},
		// Month-and-year end dates are not parsed; only the start falls back.
		{"Oct 2025 to Dec 2025", true, d(2025, 10, 1), nil},
	}
	for _, c := range cases {
		start, end := ParseAired(c.aired, c.present)
		if !eqTime(start, c.start) || !eqTime(end, c.end) {
			t.Errorf("ParseAired(%q) = %v, %v; want %v, %v", c.aired, start, end, c.start, c.end)
		}
	}
}

func eqTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func TestListingLinks(t *testing.T) {
	t.Run("ranking", func(t *testing.T) {
		links := ReadRankingLinks(animeFixture(t, "topanime-limit-50.html"))
		if len(links) != 50 {
			t.Fatalf("got %d links, want 50", len(links))
		}
		if links[0].Name != "Cowboy Bebop" || links[0].Href != "https://myanimelist.net/anime/1/Cowboy_Bebop" {
			t.Errorf("first = %+v", links[0])
		}
	})
	t.Run("newly added", func(t *testing.T) {
		links := ReadNewlyAddedLinks(animeFixture(t, "anime-newly-added.html"))
		if len(links) != 50 {
			t.Fatalf("got %d links, want 50", len(links))
		}
		first := links[0]
		if first.Href != "https://myanimelist.net/anime/65730/Vibe-ID__Madog" {
			t.Errorf("first href = %q", first.Href)
		}
		// textContent, untrimmed, as Node stored it.
		if strings.TrimSpace(first.Name) != "Vibe-ID: Madog" || first.Name == "Vibe-ID: Madog" {
			t.Errorf("first name = %q", first.Name)
		}
	})
	t.Run("season", func(t *testing.T) {
		links := ReadSeasonalLinks(animeFixture(t, "season-2025-summer.html"))
		// The fixture keeps three titles per list; two lists carry key-1
		// (TV New and TV Continuing).
		if len(links) != 6 {
			t.Fatalf("got %d links, want 6: %+v", len(links), links)
		}
		if links[0].Name != "Dandadan 2nd Season" || links[0].Href != "https://myanimelist.net/anime/60543/Dandadan_2nd_Season" {
			t.Errorf("first = %+v", links[0])
		}
	})
	t.Run("season name fallback", func(t *testing.T) {
		doc := animeHTML(t, `<div class="seasonal-anime-list js-seasonal-anime-list js-seasonal-anime-list-key-1"><a class="link-title" href="/anime/1/X">  </a></div>
			<div class="seasonal-anime-list js-seasonal-anime-list js-seasonal-anime-list-key-2"><a class="link-title" href="/anime/2/Y">Y</a></div>`)
		links := ReadSeasonalLinks(doc)
		if len(links) != 1 || links[0].Name != "Unknown" || links[0].Href != "/anime/1/X" {
			t.Errorf("links = %+v", links)
		}
	})
}
