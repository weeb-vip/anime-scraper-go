package myanimelist

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"

	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

var (
	reIndexGenreHref = regexp.MustCompile(`^/(anime|manga)/genre/(\d+)/`)
	// "Action (5,076)", "Idols (Female) (449)": the title count comes last.
	reIndexCount = regexp.MustCompile(`\s*\([\d,]+\)$`)
)

var indexSections = map[string]GenreSection{
	"Genres":          SectionGenre,
	"Explicit Genres": SectionExplicitGenre,
	"Themes":          SectionTheme,
	"Demographics":    SectionDemographic,
}

// readGenreIndex reads a saved MAL genre index page: each section header
// followed by its .genre-link block of /<kind>/genre/<id>/ links.
func readGenreIndex(t *testing.T, fixture, kind string) []Genre {
	t.Helper()
	f, err := os.Open(filepath.Join("parse", "testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	doc, err := goquery.NewDocumentFromReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var out []Genre
	doc.Find(".normal_header").Each(func(_ int, h *goquery.Selection) {
		section, ok := indexSections[strings.TrimSpace(h.Text())]
		if !ok {
			t.Errorf("%s: unexpected section %q", fixture, h.Text())
			return
		}
		h.Next().Filter(".genre-link").Find("a.genre-name-link").Each(func(_ int, a *goquery.Selection) {
			href, _ := a.Attr("href")
			m := reIndexGenreHref.FindStringSubmatch(href)
			if m == nil || m[1] != kind {
				t.Errorf("%s: unexpected link %q", fixture, href)
				return
			}
			id, _ := strconv.Atoi(m[2])
			name := reIndexCount.ReplaceAllString(strings.TrimSpace(a.Text()), "")
			out = append(out, Genre{ID: id, Name: name, Section: section})
		})
	})
	return out
}

func TestGenreTablesMatchMALIndex(t *testing.T) {
	for _, c := range []struct {
		kind    taxonomy.MediaKind
		mal     string
		fixture string
	}{
		{taxonomy.MediaAnime, "anime", "anime-genres-index.html"},
		{taxonomy.MediaWork, "manga", "manga-genres-index.html"},
	} {
		t.Run(c.mal, func(t *testing.T) {
			want := readGenreIndex(t, c.fixture, c.mal)
			if len(want) < 70 {
				t.Fatalf("read only %d genres from %s", len(want), c.fixture)
			}
			if got := Genres(c.kind); !reflect.DeepEqual(got, want) {
				t.Errorf("table differs from %s:\n got %+v\nwant %+v", c.fixture, got, want)
			}
			ids, names := map[int]bool{}, map[string]bool{}
			for _, g := range want {
				if ids[g.ID] || names[taxonomy.KeyFor(g.Name)] {
					t.Errorf("duplicate id or name: %+v", g)
				}
				ids[g.ID], names[taxonomy.KeyFor(g.Name)] = true, true
			}
		})
	}
}

// The ids the page fixtures link to agree with the table.
func TestGenreKey_MatchesPageFixtures(t *testing.T) {
	for _, c := range []struct {
		kind taxonomy.MediaKind
		name string
		want string
	}{
		{taxonomy.MediaAnime, "Action", "anime:1"},
		{taxonomy.MediaAnime, "Military", "anime:38"},
		{taxonomy.MediaAnime, "Shounen", "anime:27"},
		{taxonomy.MediaAnime, "Seinen", "anime:42"},
		{taxonomy.MediaWork, "Seinen", "manga:41"},
		{taxonomy.MediaWork, "Award Winning", "manga:46"},
		{taxonomy.MediaWork, "Adult Cast", "manga:50"},
		{taxonomy.MediaAnime, "  slice   OF life ", "anime:36"},
		{taxonomy.MediaAnime, "idols (female)", "anime:60"},
	} {
		got, ok := GenreKey(c.kind, c.name)
		if !ok || got != c.want {
			t.Errorf("GenreKey(%s, %q) = %q, %v; want %q", c.kind, c.name, got, ok, c.want)
		}
	}
	if _, ok := GenreKey(taxonomy.MediaAnime, "Dementia"); ok {
		t.Error("retired name Dementia should not be known")
	}
}

func TestSourceTagsForNames(t *testing.T) {
	tags, unknown := SourceTagsForNames(taxonomy.MediaAnime, []string{"Action", " sci-fi ", "", "Shounen Ai", "action", "Shounen  Ai"})
	want := []taxonomy.SourceTag{
		{Source: "myanimelist", Key: "anime:1", Name: "Action"},
		{Source: "myanimelist", Key: "anime:24", Name: "sci-fi"},
		{Source: "myanimelist", Key: "shounen ai", Name: "Shounen Ai"},
	}
	if !reflect.DeepEqual(tags, want) {
		t.Errorf("tags = %+v, want %+v", tags, want)
	}
	if !reflect.DeepEqual(unknown, []string{"Shounen Ai"}) {
		t.Errorf("unknown = %q", unknown)
	}
}

func TestSourceTagsForNamesHalvesDoubledNames(t *testing.T) {
	tags, unknown := SourceTagsForNames(taxonomy.MediaAnime, []string{"ActionAction", "Slice of LifeSlice of Life", "Action", "NotAGenreNotAGenre"})
	sol, _ := GenreKey(taxonomy.MediaAnime, "Slice of Life")
	want := []taxonomy.SourceTag{
		{Source: "myanimelist", Key: "anime:1", Name: "Action"},
		{Source: "myanimelist", Key: sol, Name: "Slice of Life"},
		{Source: "myanimelist", Key: taxonomy.KeyFor("NotAGenreNotAGenre"), Name: "NotAGenreNotAGenre"},
	}
	if !reflect.DeepEqual(tags, want) {
		t.Errorf("tags = %+v, want %+v", tags, want)
	}
	// Only a doubled name whose half is a known genre is halved.
	if !reflect.DeepEqual(unknown, []string{"NotAGenreNotAGenre"}) {
		t.Errorf("unknown = %q", unknown)
	}
}
