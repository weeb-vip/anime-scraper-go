package taxonomy

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy/seed"
	"gopkg.in/yaml.v3"
)

// Column widths in the tag tables.
const (
	maxSlug   = 100
	maxName   = 100
	maxSource = 40
	maxKey    = 200
)

var (
	slugPattern   = regexp.MustCompile(`^[a-z0-9]+([-_][a-z0-9]+)*$`)
	malKey        = regexp.MustCompile(`^(anime|manga):[1-9][0-9]*$`)
	anilistTagKey = regexp.MustCompile(`^tag:[1-9][0-9]*$`)
	kitsuKey      = regexp.MustCompile(`^category:[1-9][0-9]*$`)
	categories    = map[string]bool{
		string(taxonomy.CategoryGenre): true, string(taxonomy.CategoryTheme): true,
		string(taxonomy.CategoryDemographic): true, string(taxonomy.CategorySetting): true,
		string(taxonomy.CategoryContent): true, string(taxonomy.CategoryFormat): true,
	}
)

// ParseSeed reads a tags.yaml. Unknown fields are an error, so a misspelt
// key does not silently drop data.
func ParseSeed(b []byte) (seed.File, error) {
	var f seed.File
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return seed.File{}, fmt.Errorf("taxonomy: reading tags.yaml: %w", err)
	}
	return f, nil
}

// ValidKey reports whether key is in source's key format (internal/taxonomy
// key.go): MAL "anime:<id>"/"manga:<id>", AniList "genre:<KeyFor(name)>" or
// "tag:<id>", Kitsu "category:<id>", MangaUpdates "genre:<KeyFor(name)>" or
// "category:<KeyFor(name)>", any other source KeyFor(name).
func ValidKey(source, key string) error {
	if key == "" {
		return errors.New("empty key")
	}
	if len(key) > maxKey {
		return fmt.Errorf("key %q is longer than %d", key, maxKey)
	}
	ok := false
	switch source {
	case taxonomy.SourceMyAnimeList:
		ok = malKey.MatchString(key)
	case taxonomy.SourceAniList:
		if name, isGenre := strings.CutPrefix(key, "genre:"); isGenre {
			ok = name != "" && taxonomy.KeyFor(name) == name
		} else {
			ok = anilistTagKey.MatchString(key)
		}
	case taxonomy.SourceKitsu:
		ok = kitsuKey.MatchString(key)
	case taxonomy.SourceMangaUpdate:
		name, isGenre := strings.CutPrefix(key, "genre:")
		if !isGenre {
			name, isGenre = strings.CutPrefix(key, "category:")
		}
		ok = isGenre && name != "" && taxonomy.KeyFor(name) == name
	default:
		ok = taxonomy.KeyFor(key) == key
	}
	if !ok {
		return fmt.Errorf("%s key %q is not in the source's key format", source, key)
	}
	return nil
}

// Validate checks a tag file: slugs unique and well formed, names present,
// categories known, parents existing and acyclic, every (source, key) valid
// for its source and listed once across the tags and the ignore list. It
// reports every problem it finds.
func Validate(f seed.File) error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	parent := map[string]string{}
	for i, t := range f.Tags {
		where := fmt.Sprintf("tags[%d] (%s)", i, t.Slug)
		switch {
		case t.Slug == "":
			bad("%s: no slug", where)
		case len(t.Slug) > maxSlug || !slugPattern.MatchString(t.Slug):
			bad("%s: slug must be lowercase words joined by - or _, at most %d long", where, maxSlug)
		}
		if _, dup := parent[t.Slug]; dup && t.Slug != "" {
			bad("%s: duplicate slug", where)
		}
		parent[t.Slug] = t.Parent
		if strings.TrimSpace(t.Name) == "" {
			bad("%s: no name", where)
		} else if len(t.Name) > maxName {
			bad("%s: name longer than %d", where, maxName)
		}
		if !categories[t.Category] {
			bad("%s: unknown category %q", where, t.Category)
		}
	}
	for i, t := range f.Tags {
		if t.Parent == "" {
			continue
		}
		if _, ok := parent[t.Parent]; !ok {
			bad("tags[%d] (%s): parent %q is not a tag in the file", i, t.Slug, t.Parent)
		}
	}
	// A cycle: following parents from some tag comes back to it.
	inCycle := map[string]bool{}
	for _, t := range f.Tags {
		seen := map[string]bool{}
		for s := t.Slug; s != "" && !seen[s]; s = parent[s] {
			seen[s] = true
			if parent[s] == t.Slug {
				inCycle[t.Slug] = true
			}
		}
	}
	if len(inCycle) > 0 {
		slugs := make([]string, 0, len(inCycle))
		for s := range inCycle {
			slugs = append(slugs, s)
		}
		sort.Strings(slugs)
		bad("parent cycle through %s", strings.Join(slugs, ", "))
	}

	listed := map[[2]string]string{}
	ref := func(where, source, key string) {
		if source == "" {
			bad("%s: no source", where)
			return
		}
		if len(source) > maxSource || taxonomy.KeyFor(source) != source || strings.Contains(source, " ") {
			bad("%s: source %q must be one lowercase word", where, source)
		}
		if err := ValidKey(source, key); err != nil {
			bad("%s: %v", where, err)
		}
		k := [2]string{source, key}
		if first, dup := listed[k]; dup {
			bad("%s: %s %q is already listed at %s", where, source, key, first)
			return
		}
		listed[k] = where
	}
	for i, t := range f.Tags {
		sources := make([]string, 0, len(t.Aliases))
		for s := range t.Aliases {
			sources = append(sources, s)
		}
		sort.Strings(sources)
		for _, s := range sources {
			for _, key := range t.Aliases[s] {
				ref(fmt.Sprintf("tags[%d] (%s)", i, t.Slug), s, key)
			}
		}
	}
	for i, r := range f.Ignore {
		ref(fmt.Sprintf("ignore[%d]", i), r.Source, r.Key)
	}
	return errors.Join(errs...)
}
