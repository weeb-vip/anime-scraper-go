package parse

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"

	workrepo "github.com/weeb-vip/anime-scraper-go/internal/db/repositories/work"
)

// mangaFixture parses testdata/name. manga-267-hellsing.html and
// manga-2-berserk.html are MAL's /manga/267 and /manga/2 as served in
// December 2026.
func mangaFixture(t *testing.T, name string) *goquery.Document {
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

func mangaHTML(t *testing.T, markup string) *goquery.Document {
	t.Helper()
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(markup))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestReadSidebar_Hellsing(t *testing.T) {
	rows := ReadSidebar(mangaFixture(t, "manga-267-hellsing.html"))

	text := map[string]string{
		"english":   "Hellsing",
		"japanese":  "ヘルシング",
		"synonyms":  "Hellsing Cross Fire, Crossfire",
		"type":      "Manga",
		"volumes":   "10",
		"chapters":  "92",
		"status":    "Finished",
		"published": "Apr  30, 1997 to Sep  30, 2008",
		"members":   "109,830",
		"favorites": "6,124",
		"missing":   "",
	}
	for label, want := range text {
		if got := RowText(rows, label); got != want {
			t.Errorf("RowText(%q) = %q, want %q", label, got, want)
		}
	}

	if got, want := RowList(rows, "authors"), []string{"Hirano, Kouta"}; !reflect.DeepEqual(got, want) {
		t.Errorf("authors = %q, want %q", got, want)
	}
	if got, want := RowHrefs(rows, "authors"), []string{"/people/2251/Kouta_Hirano"}; !reflect.DeepEqual(got, want) {
		t.Errorf("author hrefs = %q, want %q", got, want)
	}
	if got, want := RowList(rows, "genres"), []string{"Action", "Horror", "Supernatural"}; !reflect.DeepEqual(got, want) {
		t.Errorf("genres = %q, want %q", got, want)
	}
	if got, want := RowList(rows, "demographic"), []string{"Seinen"}; !reflect.DeepEqual(got, want) {
		t.Errorf("demographic = %q, want %q", got, want)
	}
	if got, want := RowList(rows, "serialization"), []string{"Young King OURs"}; !reflect.DeepEqual(got, want) {
		t.Errorf("serialization = %q, want %q", got, want)
	}
	// An unlinked value falls back to the row text.
	if got, want := RowList(rows, "status"), []string{"Finished"}; !reflect.DeepEqual(got, want) {
		t.Errorf("status list = %q, want %q", got, want)
	}
	if got := RowList(rows, "missing"); len(got) != 0 {
		t.Errorf("missing list = %q, want empty", got)
	}
}

func TestReadSidebar_BerserkKeepsAuthorsWhole(t *testing.T) {
	rows := ReadSidebar(mangaFixture(t, "manga-2-berserk.html"))

	// "Miura, Kentarou" has a comma inside the name: reading anchors is what
	// keeps it whole.
	if got, want := RowList(rows, "authors"), []string{"Miura, Kentarou", "Studio Gaga"}; !reflect.DeepEqual(got, want) {
		t.Errorf("authors = %q, want %q", got, want)
	}
	if got, want := RowHrefs(rows, "authors"), []string{"/people/1868/Kentarou_Miura", "/people/49592/Studio_Gaga"}; !reflect.DeepEqual(got, want) {
		t.Errorf("author hrefs = %q, want %q", got, want)
	}
	if got := RowText(rows, "volumes"); got != "Unknown" {
		t.Errorf("volumes = %q", got)
	}
	if got := RowText(rows, "published"); got != "Aug  25, 1989 to ?" {
		t.Errorf("published = %q", got)
	}
}

func TestReadSidebar_Rows(t *testing.T) {
	doc := mangaHTML(t, `<div id="content"><table><tr><td>
		<div class="spaceit_pad"><span class="dark_text">Authors:</span>
			<a href="/people/1/A">Yukimura, Makoto</a> (Story &amp; Art)</div>
		<div class="spaceit_pad">no label here</div>
	</td></tr></table></div>
	<div class="spaceit_pad"><span>Outside:</span> not in #content td</div>`)
	rows := ReadSidebar(doc)
	want := []SidebarRow{
		{Label: "authors", Text: "Yukimura, Makoto (Story & Art)", Links: []string{"Yukimura, Makoto"}, Hrefs: []string{"/people/1/A"}},
		{Label: "", Text: "no label here", Links: []string{}, Hrefs: []string{}},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("ReadSidebar = %#v\nwant %#v", rows, want)
	}
}

func TestReadRomajiTitle(t *testing.T) {
	cases := []struct {
		name, markup, want string
	}{
		{"fixture heading", "", "Hellsing"},
		{
			"nested English title is not run into it",
			`<h1 class="h1-title"><span itemprop="name">Karakai Jouzu no Takagi-san<br>
				<span class="title-english">Teasing Master Takagi-san</span></span></h1>`,
			"Karakai Jouzu no Takagi-san",
		},
		{"no heading", `<h1>Nothing</h1>`, ""},
		{"heading with only nested text", `<div class="h1-title"><span itemprop="name"> <b>x</b> </span></div>`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var doc *goquery.Document
			if tc.markup == "" {
				doc = mangaFixture(t, "manga-267-hellsing.html")
			} else {
				doc = mangaHTML(t, tc.markup)
			}
			if got := ReadRomajiTitle(doc); got != tc.want {
				t.Errorf("ReadRomajiTitle = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMalNumber(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	cases := []struct {
		in   string
		want *float64
	}{
		{"1,234,567", f(1234567)},
		{"#377", f(377)},
		{"8.29", f(8.29)},
		{"10\n", f(10)},
		{"Unknown", nil},
		{"N/A", nil},
		{"", nil},
		{"1.2.3", nil},
	}
	for _, tc := range cases {
		got := MalNumber(tc.in)
		if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Errorf("MalNumber(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	if got := MalInt("109,830"); got == nil || *got != 109830 {
		t.Errorf("MalInt = %v", got)
	}
	if got := MalInt("Unknown"); got != nil {
		t.Errorf("MalInt(Unknown) = %v", *got)
	}
}

func TestToWorkType(t *testing.T) {
	cases := map[string]workrepo.Type{
		"Manga":         workrepo.TypeManga,
		"Light Novel":   workrepo.TypeLightNovel,
		" novel ":       workrepo.TypeNovel,
		"Web Manga":     workrepo.TypeWebManga,
		"Web Novel":     workrepo.TypeWebNovel,
		"One-shot":      workrepo.TypeOneShot,
		"Oneshot":       workrepo.TypeOneShot,
		"Doujinshi":     workrepo.TypeDoujinshi,
		"Manhwa":        workrepo.TypeManhwa,
		"Manhua":        workrepo.TypeManhua,
		"4-koma Manga":  workrepo.TypeFourKoma,
		"4-koma":        workrepo.TypeFourKoma,
		"Something new": workrepo.TypeManga,
		"":              workrepo.TypeManga,
	}
	for in, want := range cases {
		if got := ToWorkType(in); got != want {
			t.Errorf("ToWorkType(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestMalIDFromURL(t *testing.T) {
	if got := MalIDFromURL("https://myanimelist.net/manga/267/Hellsing"); got == nil || *got != 267 {
		t.Errorf("got %v", got)
	}
	if got := MalIDFromURL("https://myanimelist.net/anime/267/Hellsing"); got != nil {
		t.Errorf("anime URL gave %d", *got)
	}
}

func TestParsePublished(t *testing.T) {
	day := func(y int, m time.Month, d int) *time.Time {
		v := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		return &v
	}
	cases := []struct {
		in       string
		from, to *time.Time
	}{
		{"Aug 13, 2005 to Jul 8, 2021", day(2005, time.August, 13), day(2021, time.July, 8)},
		{"Aug 13, 2005 to ?", day(2005, time.August, 13), nil},
		// MAL pads the day with a second space.
		{"Dec  22, 1995 to May  10, 2005", day(1995, time.December, 22), day(2005, time.May, 10)},
		{"Apr 1989 to Mar 1997", day(1989, time.April, 1), day(1997, time.March, 1)},
		{"1995", day(1995, time.January, 1), nil},
		{"1995 to 2001", day(1995, time.January, 1), day(2001, time.January, 1)},
		{"aug 13, 2005", day(2005, time.August, 13), nil},
		{"Not available", nil, nil},
		{"  not available ", nil, nil},
		{"", nil, nil},
		{"? to ?", nil, nil},
		// Not dates date-fns would accept: no approximate answers.
		{"Feb 30, 2001", nil, nil},
		{"August 13, 2005", nil, nil},
		{"Aug 05, 2005", nil, nil},
		{"0", nil, nil},
		{"sometime", nil, nil},
	}
	for _, tc := range cases {
		from, to := ParsePublished(tc.in)
		if !reflect.DeepEqual(from, tc.from) || !reflect.DeepEqual(to, tc.to) {
			t.Errorf("ParsePublished(%q) = %v, %v; want %v, %v", tc.in, from, to, tc.from, tc.to)
		}
	}
}

func TestCleanScrapedList(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"nil", nil, []string{}},
		{"placeholder pair", []string{"None found", " add some"}, []string{}},
		{"trims and drops empties", []string{" Sunrise", "", "  ", "Bones "}, []string{"Sunrise", "Bones"}},
		{"placeholders any case", []string{"None", "N/A", "UNKNOWN", "Kodansha"}, []string{"Kodansha"}},
		{"dedupes keeping order", []string{"Miura, Kentarou", "Studio Gaga", "Miura, Kentarou"}, []string{"Miura, Kentarou", "Studio Gaga"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CleanScrapedList(tc.in); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("CleanScrapedList(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
