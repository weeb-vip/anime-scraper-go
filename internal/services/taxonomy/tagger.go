package taxonomy

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/media_source_tag"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/tag_alias"
	"github.com/weeb-vip/anime-scraper-go/internal/db/repositories/unmapped_tag"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

func checkKind(kind taxonomy.MediaKind) error {
	if kind != taxonomy.MediaAnime && kind != taxonomy.MediaWork {
		return fmt.Errorf("taxonomy: unknown media kind %q", kind)
	}
	return nil
}

// sourceRows turns a source's tags into media_source_tag rows: a missing key
// is KeyFor(name), a missing name is the key, ranks are clamped to 0..100,
// and tags sharing a key are merged (first name, highest rank, spoiler if
// any says so). Tags with neither key nor name are dropped.
func sourceRows(kind taxonomy.MediaKind, mediaID, source string, tags []taxonomy.SourceTag) ([]media_source_tag.MediaSourceTag, error) {
	rows := make([]media_source_tag.MediaSourceTag, 0, len(tags))
	at := map[string]int{}
	for _, t := range tags {
		if t.Source != "" && t.Source != source {
			return nil, fmt.Errorf("taxonomy: %s tag %q passed as %s", t.Source, t.Key, source)
		}
		key := t.Key
		if key == "" {
			key = taxonomy.KeyFor(t.Name)
		}
		if key == "" {
			continue
		}
		name := t.Name
		if name == "" {
			name = key
		}
		var rank *int16
		if t.Rank != nil {
			r := int16(min(max(*t.Rank, 0), 100))
			rank = &r
		}
		if i, ok := at[key]; ok {
			row := &rows[i]
			row.IsSpoiler = row.IsSpoiler || t.Spoiler
			if rank != nil && (row.Rank == nil || *rank > *row.Rank) {
				row.Rank = rank
			}
			continue
		}
		at[key] = len(rows)
		rows = append(rows, media_source_tag.MediaSourceTag{
			MediaKind: string(kind),
			MediaID:   mediaID,
			Source:    source,
			SourceKey: key,
			Name:      name,
			Rank:      rank,
			IsSpoiler: t.Spoiler,
		})
	}
	// Key order, so concurrent writers of one title lock rows in one order.
	sort.Slice(rows, func(i, j int) bool { return rows[i].SourceKey < rows[j].SourceKey })
	return rows, nil
}

func (s *TaxonomyService) SetSourceTags(ctx context.Context, kind taxonomy.MediaKind, mediaID, source string, tags []taxonomy.SourceTag) error {
	if err := checkKind(kind); err != nil {
		return err
	}
	if mediaID == "" || source == "" {
		return errors.New("taxonomy: SetSourceTags needs a media id and a source")
	}
	rows, err := sourceRows(kind, mediaID, source, tags)
	if err != nil {
		return err
	}
	return s.store.InTx(ctx, func(r Repos) error {
		if err := r.SourceTags.Replace(ctx, string(kind), mediaID, source, rows); err != nil {
			return fmt.Errorf("taxonomy: saving %s tags of %s %s: %w", source, kind, mediaID, err)
		}
		keys := make([]string, len(rows))
		names := make(map[string]string, len(rows))
		for i, row := range rows {
			keys[i] = row.SourceKey
			names[row.SourceKey] = row.Name
		}
		missing, err := r.Aliases.MissingKeys(ctx, source, keys)
		if err != nil {
			return err
		}
		// Sorted, so two titles queueing the same keys lock their rows in
		// the same order.
		sort.Strings(missing)
		for _, key := range missing {
			if err := r.Unmapped.Seen(ctx, unmapped_tag.Sighting{
				Source: source, SourceKey: key, Name: names[key],
				MediaKind: string(kind), MediaID: mediaID,
			}); err != nil {
				return fmt.Errorf("taxonomy: queueing %s/%s: %w", source, key, err)
			}
		}
		if err := r.MediaTags.RetagMedia(ctx, string(kind), mediaID); err != nil {
			return fmt.Errorf("taxonomy: deriving tags of %s %s: %w", kind, mediaID, err)
		}
		return nil
	})
}

func (s *TaxonomyService) MapAlias(ctx context.Context, source, key string, tagID *int64, by string) error {
	if source == "" || key == "" || by == "" {
		return errors.New("taxonomy: MapAlias needs a source, a key and who mapped it")
	}
	return s.store.InTx(ctx, func(r Repos) error {
		if err := r.Aliases.Upsert(ctx, &tag_alias.TagAlias{
			Source: source, SourceKey: key, TagID: tagID, Ignored: tagID == nil, CreatedBy: by,
		}); err != nil {
			return fmt.Errorf("taxonomy: mapping %s/%s: %w", source, key, err)
		}
		if err := r.Unmapped.Delete(ctx, source, key); err != nil {
			return err
		}
		_, err := r.MediaTags.RetagSourceKey(ctx, source, key)
		return err
	})
}

func (s *TaxonomyService) Retag(ctx context.Context) error {
	_, err := s.RetagAll(ctx)
	return err
}

func (s *TaxonomyService) RetagAll(ctx context.Context) (int, error) {
	var n int
	err := s.store.InTx(ctx, func(r Repos) error {
		var err error
		n, err = r.MediaTags.RetagAll(ctx)
		return err
	})
	return n, err
}
