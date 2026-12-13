package taxonomy

import (
	"context"
	"fmt"
	"sort"

	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/tag"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/tag_alias"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy/seed"
)

// SeedAuthor is tag_alias.created_by for aliases from tags.yaml.
const SeedAuthor = "seed"

func (s *TaxonomyService) LoadSeed(ctx context.Context) (LoadResult, error) {
	f, err := ParseSeed(seed.TagsYAML)
	if err != nil {
		return LoadResult{}, err
	}
	return s.Load(ctx, f)
}

func (s *TaxonomyService) Load(ctx context.Context, f seed.File) (LoadResult, error) {
	if err := Validate(f); err != nil {
		return LoadResult{}, fmt.Errorf("taxonomy: invalid tag file: %w", err)
	}
	var res LoadResult
	err := s.store.InTx(ctx, func(r Repos) error {
		res = LoadResult{}
		ids := make(map[string]int64, len(f.Tags))
		inserted := map[string]bool{}
		for _, t := range f.Tags {
			row := &tag.Tag{Slug: t.Slug, Name: t.Name, Category: t.Category, IsAdult: t.Adult}
			if t.Description != "" {
				d := t.Description
				row.Description = &d
			}
			id, ins, err := r.Tags.InsertIfMissing(ctx, row)
			if err != nil {
				return fmt.Errorf("taxonomy: inserting tag %s: %w", t.Slug, err)
			}
			ids[t.Slug] = id
			if ins {
				inserted[t.Slug] = true
				res.Tags++
			}
		}
		// Parents only on tags this load created: an existing tag's parent
		// is the admin panel's to change.
		for _, t := range f.Tags {
			if t.Parent == "" || !inserted[t.Slug] {
				continue
			}
			if err := r.Tags.SetParent(ctx, ids[t.Slug], ids[t.Parent]); err != nil {
				return fmt.Errorf("taxonomy: linking %s to parent %s: %w", t.Slug, t.Parent, err)
			}
			res.Parents++
		}

		var added []tag_alias.TagAlias
		add := func(a tag_alias.TagAlias) error {
			ins, err := r.Aliases.InsertIfMissing(ctx, &a)
			if err != nil {
				return fmt.Errorf("taxonomy: inserting alias %s/%s: %w", a.Source, a.SourceKey, err)
			}
			if ins {
				added = append(added, a)
			}
			return nil
		}
		for _, t := range f.Tags {
			id := ids[t.Slug]
			sources := make([]string, 0, len(t.Aliases))
			for src := range t.Aliases {
				sources = append(sources, src)
			}
			sort.Strings(sources)
			for _, src := range sources {
				for _, key := range t.Aliases[src] {
					if err := add(tag_alias.TagAlias{Source: src, SourceKey: key, TagID: &id, CreatedBy: SeedAuthor}); err != nil {
						return err
					}
				}
			}
			res.Aliases = len(added)
		}
		for _, ref := range f.Ignore {
			if err := add(tag_alias.TagAlias{Source: ref.Source, SourceKey: ref.Key, Ignored: true, CreatedBy: SeedAuthor}); err != nil {
				return err
			}
		}
		res.Ignored = len(added) - res.Aliases

		// A new alias settles any queued sighting of its source tag and
		// changes what the titles carrying it derive to.
		for _, a := range added {
			if err := r.Unmapped.Delete(ctx, a.Source, a.SourceKey); err != nil {
				return err
			}
			n, err := r.MediaTags.RetagSourceKey(ctx, a.Source, a.SourceKey)
			if err != nil {
				return fmt.Errorf("taxonomy: retagging %s/%s: %w", a.Source, a.SourceKey, err)
			}
			res.Retagged += n
		}
		return nil
	})
	if err != nil {
		return LoadResult{}, err
	}
	return res, nil
}

func (r LoadResult) String() string {
	return fmt.Sprintf("%d new tags, %d parents linked, %d new aliases, %d new ignored, %d titles retagged",
		r.Tags, r.Parents, r.Aliases, r.Ignored, r.Retagged)
}
