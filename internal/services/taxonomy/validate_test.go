package taxonomy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy/seed"
)

// The shipped tags.yaml must parse and validate, whatever it lists.
func TestEmbeddedSeedIsValid(t *testing.T) {
	f, err := ParseSeed(seed.TagsYAML)
	require.NoError(t, err)
	require.NoError(t, Validate(f))
}

func TestParseSeedRejectsUnknownFields(t *testing.T) {
	_, err := ParseSeed([]byte("tags:\n  - slug: a\n    nmae: A\n"))
	assert.Error(t, err)
	_, err = ParseSeed([]byte("tags: [\n"))
	assert.Error(t, err)
	f, err := ParseSeed([]byte("tags:\n  - slug: a\n    name: A\n    category: genre\n    aliases:\n      anilist: [\"genre:a\"]\nignore:\n  - {source: kitsu, key: \"category:3\", note: x}\n"))
	require.NoError(t, err)
	assert.Equal(t, []string{"genre:a"}, f.Tags[0].Aliases["anilist"])
	assert.Equal(t, "category:3", f.Ignore[0].Key)
}

func TestValidKey(t *testing.T) {
	for _, c := range []struct {
		source, key string
		ok          bool
	}{
		{"myanimelist", "anime:1", true},
		{"myanimelist", "manga:41", true},
		{"myanimelist", "1", false},
		{"myanimelist", "anime:01", false},
		{"myanimelist", "novel:1", false},
		{"anilist", "genre:slice of life", true},
		{"anilist", "genre:Slice of Life", false},
		{"anilist", "genre: action", false},
		{"anilist", "genre:", false},
		{"anilist", "tag:23", true},
		{"anilist", "tag:x", false},
		{"anilist", "action", false},
		{"kitsu", "category:150", true},
		{"kitsu", "genre:1", false},
		{"mangaupdates", "genre:sci-fi", true},
		{"mangaupdates", "genre:slice of life", true},
		{"mangaupdates", "category:absent parent/s", true},
		{"mangaupdates", "genre:Sci-fi", false},
		{"mangaupdates", "genre:", false},
		{"mangaupdates", "sci-fi", false},
		{"mangadex", "slice of life", true},
		{"mangadex", "Slice of life", false},
		{"mangadex", "", false},
	} {
		err := ValidKey(c.source, c.key)
		assert.Equal(t, c.ok, err == nil, "%s %q: %v", c.source, c.key, err)
	}
}

func TestValidate(t *testing.T) {
	require.NoError(t, Validate(testFile()))
	require.NoError(t, Validate(seed.File{}))

	cases := map[string]func(f *seed.File){
		"duplicate slug":     func(f *seed.File) { f.Tags[1].Slug = "romance" },
		"empty slug":         func(f *seed.File) { f.Tags[1].Slug = "" },
		"bad slug":           func(f *seed.File) { f.Tags[1].Slug = "Boys Love" },
		"no name":            func(f *seed.File) { f.Tags[1].Name = " " },
		"bad category":       func(f *seed.File) { f.Tags[1].Category = "mood" },
		"missing parent":     func(f *seed.File) { f.Tags[1].Parent = "drama" },
		"self parent":        func(f *seed.File) { f.Tags[0].Parent = "romance" },
		"cycle":              func(f *seed.File) { f.Tags[0].Parent = "boys-love" },
		"dup key in tags":    func(f *seed.File) { f.Tags[1].Aliases["anilist"] = []string{"genre:romance"} },
		"dup key in a tag":   func(f *seed.File) { f.Tags[1].Aliases["myanimelist"] = []string{"anime:28", "anime:28"} },
		"dup tag and ignore": func(f *seed.File) { f.Ignore = append(f.Ignore, seed.Ref{Source: "myanimelist", Key: "anime:22"}) },
		"dup in ignore":      func(f *seed.File) { f.Ignore = append(f.Ignore, f.Ignore[0]) },
		"bad mal key":        func(f *seed.File) { f.Tags[1].Aliases["myanimelist"] = []string{"28"} },
		"bad ignore key":     func(f *seed.File) { f.Ignore[0].Key = "Format" },
		"no ignore source":   func(f *seed.File) { f.Ignore[0].Source = "" },
		"bad source":         func(f *seed.File) { f.Tags[1].Aliases["Ani List"] = []string{"x"} },
	}
	for name, mutate := range cases {
		f := testFile()
		mutate(&f)
		assert.Error(t, Validate(f), name)
	}

	// Every problem is reported, not just the first.
	f := testFile()
	f.Tags[0].Category = "mood"
	f.Tags[1].Name = ""
	err := Validate(f)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown category")
	assert.Contains(t, err.Error(), "no name")
}
