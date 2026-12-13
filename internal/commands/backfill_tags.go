package commands

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/spf13/cobra"

	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// backfillPageSize is how many anime are read per query.
const backfillPageSize = 500

// errNoTagger is a real backfill run without the taxonomy wired into app.
var errNoTagger = errors.New("backfill-tags: the tag taxonomy is not wired into this build (app has no Tagger); nothing to write to. Use --dry-run to preview")

func newBackfillTagsCmd() *cobra.Command {
	var (
		dryRun bool
		limit  int
	)
	cmd := &cobra.Command{
		Use:   "backfill-tags",
		Short: "Record every anime's stored MAL genres as MyAnimeList source tags",
		Long: `Reads anime.genres for every anime that has any, maps each name to its MAL
genre id (anime:<id>) through the MAL genre index, and records the list as
what MyAnimeList says about that anime. A name not in the index is recorded
under its lowercased name, so it lands in the tag review queue.

Only anime: manga have no stored genres, so they get their tags on their next
scrape. Themes and demographics are not in anime.genres either; an anime gets
those on its next scrape.

It replaces MyAnimeList's tags on each anime, so run it once, when the
taxonomy is first wired: on an anime a scrape has already tagged, it would
drop the themes and demographics that scrape recorded until the next one.

--dry-run reads and reports but writes nothing.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 0 {
				return fmt.Errorf("--limit must be 0 (no limit) or more, got %d", limit)
			}
			a, err := newApp(cmd.Context())
			if err != nil {
				return err
			}
			defer a.Close()
			if a.tags == nil && !dryRun {
				return errNoTagger
			}
			return backfillTags(cmd.Context(), a, dryRun, limit)
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Report what would be recorded without writing anything")
	cmd.Flags().IntVar(&limit, "limit", 0, "Stop after this many anime (0: all)")
	return cmd
}

func backfillTags(ctx context.Context, a *app, dryRun bool, limit int) error {
	mode := ""
	if dryRun {
		mode = " (dry run: nothing is written)"
	}
	a.log.Info(ctx, "Backfilling MyAnimeList tags from anime.genres%s", mode)

	var (
		read, titles, tagCount, failed, empty int
		unknown                               = map[string]int{}
		after                                 string
	)
	for limit == 0 || read < limit {
		size := backfillPageSize
		if limit > 0 && limit-read < size {
			size = limit - read
		}
		page, err := a.anime.WithGenresAfter(ctx, after, size)
		if err != nil {
			return fmt.Errorf("reading anime: %w", err)
		}
		if len(page) == 0 {
			break
		}
		for _, an := range page {
			after = an.ID
			read++
			tags, names := myanimelist.SourceTagsForNames(taxonomy.MediaAnime, an.Genres)
			if len(tags) == 0 {
				// Unreadable JSON reads as an empty list; nothing to say.
				empty++
				continue
			}
			for _, n := range names {
				unknown[n]++
			}
			if !dryRun {
				if err := a.tags.SetSourceTags(ctx, taxonomy.MediaAnime, an.ID, taxonomy.SourceMyAnimeList, tags); err != nil {
					failed++
					a.log.Warn(ctx, "Could not record MyAnimeList tags for anime %s: %s", an.ID, err)
					continue
				}
			}
			titles++
			tagCount += len(tags)
		}
		a.log.Info(ctx, "Backfill progress: %d anime, %d tags so far", titles, tagCount)
	}

	verb := "Recorded"
	if dryRun {
		verb = "Would record"
	}
	a.log.Info(ctx, "%s %d MyAnimeList tags on %d anime (%d skipped with no readable genres, %d failed)", verb, tagCount, titles, empty, failed)
	if len(unknown) == 0 {
		a.log.Info(ctx, "Every genre name is in the MAL genre index")
	} else {
		names := make([]string, 0, len(unknown))
		for n := range unknown {
			names = append(names, n)
		}
		sort.Slice(names, func(i, j int) bool {
			if unknown[names[i]] != unknown[names[j]] {
				return unknown[names[i]] > unknown[names[j]]
			}
			return names[i] < names[j]
		})
		a.log.Info(ctx, "%d genre names are not in the MAL genre index (recorded by name, for review):", len(names))
		for _, n := range names {
			a.log.Info(ctx, "  %s: %d", n, unknown[n])
		}
	}
	if failed > 0 {
		return fmt.Errorf("backfill-tags: %d anime could not be tagged", failed)
	}
	return nil
}
