package seed_test

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy/seed"
)

func load(t *testing.T) seed.File {
	t.Helper()
	var f seed.File
	dec := yaml.NewDecoder(bytes.NewReader(seed.TagsYAML))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		t.Fatalf("tags.yaml: %v", err)
	}
	return f
}

var (
	slugRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	keyRe  = map[string]*regexp.Regexp{
		"myanimelist":  regexp.MustCompile(`^(anime|manga):[1-9][0-9]*$`),
		"anilist":      regexp.MustCompile(`^(genre:\S.*|tag:[1-9][0-9]*)$`),
		"mangadex":     regexp.MustCompile(`^tag:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`),
		"mangaupdates": regexp.MustCompile(`^genre:\S.*$`),
	}
	categories = map[string]bool{
		string(taxonomy.CategoryGenre): true, string(taxonomy.CategoryTheme): true,
		string(taxonomy.CategoryDemographic): true, string(taxonomy.CategorySetting): true,
		string(taxonomy.CategoryContent): true, string(taxonomy.CategoryFormat): true,
	}
)

func checkKey(t *testing.T, where, source, key string, seen map[[2]string]string) {
	t.Helper()
	re, ok := keyRe[source]
	if !ok {
		t.Errorf("%s: unknown source %q", where, source)
		return
	}
	if !re.MatchString(key) {
		t.Errorf("%s: %s key %q has the wrong format", where, source, key)
	}
	if (source == "anilist" || source == "mangaupdates") && len(key) > 6 && key[:6] == "genre:" && taxonomy.KeyFor(key[6:]) != key[6:] {
		t.Errorf("%s: %s key %q is not KeyFor(name)", where, source, key)
	}
	k := [2]string{source, key}
	if prev, dup := seen[k]; dup {
		t.Errorf("%s: %s %q already used by %s", where, source, key, prev)
	}
	seen[k] = where
}

func TestTagsYAMLIsValid(t *testing.T) {
	f := load(t)
	if len(f.Tags) == 0 {
		t.Fatal("no tags")
	}
	bySlug := map[string]seed.Tag{}
	seen := map[[2]string]string{}
	for _, tg := range f.Tags {
		if !slugRe.MatchString(tg.Slug) {
			t.Errorf("slug %q is not kebab-case", tg.Slug)
		}
		if _, dup := bySlug[tg.Slug]; dup {
			t.Errorf("slug %q twice", tg.Slug)
		}
		bySlug[tg.Slug] = tg
		if tg.Name == "" {
			t.Errorf("%s: no name", tg.Slug)
		}
		if !categories[tg.Category] {
			t.Errorf("%s: category %q", tg.Slug, tg.Category)
		}
		for source, keys := range tg.Aliases {
			for _, k := range keys {
				checkKey(t, tg.Slug, source, k, seen)
			}
		}
	}
	for _, r := range f.Ignore {
		if r.Note == "" {
			t.Errorf("ignore %s %q: no note", r.Source, r.Key)
		}
		checkKey(t, "ignore", r.Source, r.Key, seen)
	}
	// parents exist, no cycles
	for _, tg := range f.Tags {
		visited := map[string]bool{tg.Slug: true}
		for p := tg.Parent; p != ""; p = bySlug[p].Parent {
			if _, ok := bySlug[p]; !ok {
				t.Errorf("%s: parent %q does not exist", tg.Slug, p)
				break
			}
			if visited[p] {
				t.Errorf("%s: parent cycle through %q", tg.Slug, p)
				break
			}
			visited[p] = true
		}
	}
}

// TestEverySourceTermIsCovered checks that every term in the reference
// responses under sources/ is either a tag alias or ignored.
func TestEverySourceTermIsCovered(t *testing.T) {
	f := load(t)
	have := map[[2]string]bool{}
	for _, tg := range f.Tags {
		for source, keys := range tg.Aliases {
			for _, k := range keys {
				have[[2]string{source, k}] = true
			}
		}
	}
	for _, r := range f.Ignore {
		have[[2]string{r.Source, r.Key}] = true
	}
	want := func(source, key, name string) {
		if !have[[2]string{source, key}] {
			t.Errorf("%s %s (%s) is neither a tag alias nor ignored", source, key, name)
		}
	}

	for _, kind := range []string{"anime", "manga"} {
		b := read(t, "sources/myanimelist-"+kind+"-genres.html")
		re := regexp.MustCompile(`/` + kind + `/genre/(\d+)/([^"]+)"`)
		ms := re.FindAllStringSubmatch(string(b), -1)
		if len(ms) < 70 {
			t.Errorf("myanimelist %s: only %d genres in sources", kind, len(ms))
		}
		for _, m := range ms {
			want("myanimelist", kind+":"+m[1], m[2])
		}
	}

	var genres struct {
		Data struct{ GenreCollection []string }
	}
	unmarshal(t, "sources/anilist-genres.json", &genres)
	for _, g := range genres.Data.GenreCollection {
		want("anilist", "genre:"+taxonomy.KeyFor(g), g)
	}
	var tags struct {
		Data struct {
			MediaTagCollection []struct {
				ID      int
				Name    string
				IsAdult bool
			}
		}
	}
	unmarshal(t, "sources/anilist-tags.json", &tags)
	for _, tg := range tags.Data.MediaTagCollection {
		want("anilist", "tag:"+strconv.Itoa(tg.ID), tg.Name)
	}

	var md struct {
		Data []struct {
			ID         string
			Attributes struct {
				Name map[string]string
			}
		}
	}
	unmarshal(t, "sources/mangadex-tags.json", &md)
	for _, tg := range md.Data {
		want("mangadex", "tag:"+tg.ID, tg.Attributes.Name["en"])
	}

	for _, g := range mangaUpdatesGenres(t) {
		want("mangaupdates", "genre:"+taxonomy.KeyFor(g.Genre), g.Genre)
	}
}

type muGenre struct {
	ID    int
	Genre string
}

func mangaUpdatesGenres(t *testing.T) []muGenre {
	t.Helper()
	var genres []muGenre
	unmarshal(t, "sources/mangaupdates-genres.json", &genres)
	if len(genres) < 30 {
		t.Fatalf("mangaupdates: only %d genres in sources", len(genres))
	}
	return genres
}

// MangaUpdates' sexual-content genres are adult here; its others are not.
func TestMangaUpdatesAdultGenresAreAdult(t *testing.T) {
	f := load(t)
	adult := map[string]bool{}
	for _, tg := range f.Tags {
		for _, k := range tg.Aliases["mangaupdates"] {
			adult[k] = tg.Adult
		}
	}
	sexual := map[string]bool{"Adult": true, "Hentai": true, "Smut": true, "Lolicon": true, "Shotacon": true}
	for _, g := range mangaUpdatesGenres(t) {
		k := "genre:" + taxonomy.KeyFor(g.Genre)
		if adult[k] != sexual[g.Genre] {
			t.Errorf("mangaupdates %q: adult is %v, want %v", g.Genre, adult[k], sexual[g.Genre])
		}
	}
}

// AniList's adult tags stay adult here.
func TestAniListAdultTagsAreAdult(t *testing.T) {
	f := load(t)
	adult := map[string]bool{}
	for _, tg := range f.Tags {
		for _, k := range tg.Aliases["anilist"] {
			adult[k] = tg.Adult
		}
	}
	var tags struct {
		Data struct {
			MediaTagCollection []struct {
				ID      int
				Name    string
				IsAdult bool
			}
		}
	}
	unmarshal(t, "sources/anilist-tags.json", &tags)
	for _, tg := range tags.Data.MediaTagCollection {
		if tg.IsAdult && !adult["tag:"+strconv.Itoa(tg.ID)] {
			t.Errorf("anilist tag %d %q is adult on AniList but not here", tg.ID, tg.Name)
		}
	}
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func unmarshal(t *testing.T, path string, v any) {
	t.Helper()
	if err := json.Unmarshal(read(t, path), v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}
