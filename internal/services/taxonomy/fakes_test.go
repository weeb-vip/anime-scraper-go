package taxonomy

import (
	"context"
	"sort"

	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/media_source_tag"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/media_tag"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/tag"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/tag_alias"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/unmapped_tag"
)

// fakeDB is an in-memory stand-in for the taxonomy tables. It records the
// derivation calls rather than deriving.
type fakeDB struct {
	tags     []tag.Tag
	aliases  map[[2]string]tag_alias.TagAlias
	unmapped map[[2]string]unmapped_tag.UnmappedTag
	source   map[[3]string][]media_source_tag.MediaSourceTag // kind, id, source

	seen        []unmapped_tag.Sighting
	retagMedia  [][2]string
	retagKeys   [][2]string
	retagAll    int
	txs         int
	replaceErr  error
	carriers    int // what RetagSourceKey reports
	parentCalls [][2]int64
}

func newFakeDB() *fakeDB {
	return &fakeDB{
		aliases:  map[[2]string]tag_alias.TagAlias{},
		unmapped: map[[2]string]unmapped_tag.UnmappedTag{},
		source:   map[[3]string][]media_source_tag.MediaSourceTag{},
	}
}

func (f *fakeDB) InTx(_ context.Context, fn func(Repos) error) error {
	f.txs++
	return fn(Repos{
		Tags:       fakeTags{f},
		Aliases:    fakeAliases{f},
		Unmapped:   fakeUnmapped{f},
		SourceTags: fakeSourceTags{f},
		MediaTags:  fakeMediaTags{f},
	})
}

type fakeTags struct{ f *fakeDB }

func (r fakeTags) FindAll(context.Context) ([]tag.Tag, error) { return r.f.tags, nil }
func (r fakeTags) FindBySlug(_ context.Context, slug string) (*tag.Tag, error) {
	for i := range r.f.tags {
		if r.f.tags[i].Slug == slug {
			return &r.f.tags[i], nil
		}
	}
	return nil, nil
}
func (r fakeTags) InsertIfMissing(ctx context.Context, t *tag.Tag) (int64, bool, error) {
	if have, _ := r.FindBySlug(ctx, t.Slug); have != nil {
		return have.ID, false, nil
	}
	row := *t
	row.ID = int64(len(r.f.tags) + 1)
	r.f.tags = append(r.f.tags, row)
	return row.ID, true, nil
}
func (r fakeTags) SetParent(_ context.Context, id, parentID int64) error {
	r.f.parentCalls = append(r.f.parentCalls, [2]int64{id, parentID})
	p := parentID
	r.f.tags[id-1].ParentID = &p
	return nil
}

type fakeAliases struct{ f *fakeDB }

func (r fakeAliases) Find(_ context.Context, source, key string) (*tag_alias.TagAlias, error) {
	if a, ok := r.f.aliases[[2]string{source, key}]; ok {
		return &a, nil
	}
	return nil, nil
}
func (r fakeAliases) MissingKeys(_ context.Context, source string, keys []string) ([]string, error) {
	var out []string
	for _, k := range keys {
		if _, ok := r.f.aliases[[2]string{source, k}]; !ok {
			out = append(out, k)
		}
	}
	return out, nil
}
func (r fakeAliases) InsertIfMissing(_ context.Context, a *tag_alias.TagAlias) (bool, error) {
	k := [2]string{a.Source, a.SourceKey}
	if _, ok := r.f.aliases[k]; ok {
		return false, nil
	}
	r.f.aliases[k] = *a
	return true, nil
}
func (r fakeAliases) Upsert(_ context.Context, a *tag_alias.TagAlias) error {
	r.f.aliases[[2]string{a.Source, a.SourceKey}] = *a
	return nil
}

type fakeUnmapped struct{ f *fakeDB }

func (r fakeUnmapped) Seen(_ context.Context, s unmapped_tag.Sighting) error {
	r.f.seen = append(r.f.seen, s)
	k := [2]string{s.Source, s.SourceKey}
	u := r.f.unmapped[k]
	u.Source, u.SourceKey, u.Name = s.Source, s.SourceKey, s.Name
	u.SeenCount++
	r.f.unmapped[k] = u
	return nil
}
func (r fakeUnmapped) Delete(_ context.Context, source, key string) error {
	delete(r.f.unmapped, [2]string{source, key})
	return nil
}
func (r fakeUnmapped) Find(_ context.Context, source, key string) (*unmapped_tag.UnmappedTag, error) {
	if u, ok := r.f.unmapped[[2]string{source, key}]; ok {
		return &u, nil
	}
	return nil, nil
}
func (r fakeUnmapped) List(context.Context, int) ([]unmapped_tag.UnmappedTag, error) {
	var out []unmapped_tag.UnmappedTag
	for _, u := range r.f.unmapped {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SourceKey < out[j].SourceKey })
	return out, nil
}

type fakeSourceTags struct{ f *fakeDB }

func (r fakeSourceTags) Replace(_ context.Context, kind, id, source string, rows []media_source_tag.MediaSourceTag) error {
	if r.f.replaceErr != nil {
		return r.f.replaceErr
	}
	r.f.source[[3]string{kind, id, source}] = rows
	return nil
}
func (r fakeSourceTags) FindByMedia(_ context.Context, kind, id string) ([]media_source_tag.MediaSourceTag, error) {
	var out []media_source_tag.MediaSourceTag
	for k, rows := range r.f.source {
		if k[0] == kind && k[1] == id {
			out = append(out, rows...)
		}
	}
	return out, nil
}

type fakeMediaTags struct{ f *fakeDB }

func (r fakeMediaTags) FindByMedia(context.Context, string, string) ([]media_tag.MediaTag, error) {
	return nil, nil
}
func (r fakeMediaTags) RetagMedia(_ context.Context, kind, id string) error {
	r.f.retagMedia = append(r.f.retagMedia, [2]string{kind, id})
	return nil
}
func (r fakeMediaTags) RetagSourceKey(_ context.Context, source, key string) (int, error) {
	r.f.retagKeys = append(r.f.retagKeys, [2]string{source, key})
	return r.f.carriers, nil
}
func (r fakeMediaTags) RetagAll(context.Context) (int, error) {
	r.f.retagAll++
	return 7, nil
}
