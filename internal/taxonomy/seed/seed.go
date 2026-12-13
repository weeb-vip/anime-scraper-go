// Package seed holds the starting tag list, tags.yaml, embedded in the binary.
// On start-up the taxonomy loads any tag or alias it does not have yet; edits
// made in the admin panel win over the file after that.
package seed

import _ "embed"

//go:embed tags.yaml
var TagsYAML []byte

// File is tags.yaml's shape.
type File struct {
	Tags []Tag `yaml:"tags"`
	// Ignore lists source tags that map to nothing (format words a source
	// files as tags, duplicates of a field we store elsewhere).
	Ignore []Ref `yaml:"ignore"`
}

// Tag is one canonical tag and every source spelling that maps to it.
type Tag struct {
	Slug        string `yaml:"slug"`
	Name        string `yaml:"name"`
	Category    string `yaml:"category"` // genre | theme | demographic | setting | content | format
	Adult       bool   `yaml:"adult,omitempty"`
	Parent      string `yaml:"parent,omitempty"` // another tag's slug
	Description string `yaml:"description,omitempty"`
	// Aliases: source name -> source keys (taxonomy/key.go has the formats).
	Aliases map[string][]string `yaml:"aliases,omitempty"`
}

// Ref is one source tag.
type Ref struct {
	Source string `yaml:"source"`
	Key    string `yaml:"key"`
	Note   string `yaml:"note,omitempty"`
}
