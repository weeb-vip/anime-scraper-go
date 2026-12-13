package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/httpapi"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/mangadex"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/mangaupdates"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

// The manga crosswalk sources: `sync mangadex` ties MangaDex manga to our
// works by their MAL link and records each one's MangaUpdates link;
// `sync mangaupdates` then fetches those series. Both are match-only.

type mangaSyncFlags struct {
	ids, updatedSince, endpoint string
	limit, maxRead, perMinute   int
	dryRun                      bool
}

func newSyncMangaDexCmd() *cobra.Command {
	var f mangaSyncFlags
	cmd := &cobra.Command{
		Use:   "mangadex",
		Short: "Match MangaDex manga to our works by their MAL link; record their MangaUpdates ids and MangaDex tags",
		Long: `Walks MangaDex manga (or the given ids) and matches each to one of our works
through its MAL link; a manga that is not ours is skipped, never created.
A matched manga's MangaUpdates link becomes the work's mangaupdates
external_id (the crosswalk "sync mangaupdates" reads), and its tags go to the
tag taxonomy. MangaDex wins no merged field.

A first, full crosswalk walks everything: --updated-since 2018-01-01.`,
		Example: `  anime-scraper sync mangadex --updated-since 2018-01-01
  anime-scraper sync mangadex --updated-since 7d --dry-run
  anime-scraper sync mangadex --ids 801513ba-a712-498c-8f57-cae55b38cc92`,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts, err := f.mangaDexOptions(time.Now())
			if err != nil {
				return err
			}
			a, err := newApp(cmd.Context())
			if err != nil {
				return err
			}
			defer a.Close()
			client := mangadex.NewClient(f.perMinute, a.log.Named("MangaDex"))
			if f.endpoint != "" {
				client.BaseURL = strings.TrimRight(f.endpoint, "/")
			}
			return runSync(cmd.Context(), a, "MangaDex", progress.KindMangaDex, mangadex.NewSource(client), client, opts)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.ids, "ids", "", "comma-separated MangaDex manga ids (UUIDs) to sync")
	fl.StringVar(&f.updatedSince, "updated-since", "", "sync what MangaDex changed in this window (7d, 12h) or since a date (2018-01-01: everything)")
	f.common(cmd, mangadex.DefaultPerMinute, mangadex.MaxPerMinute, "MangaDex")
	return cmd
}

func newSyncMangaUpdatesCmd() *cobra.Command {
	var f mangaSyncFlags
	cmd := &cobra.Command{
		Use:   "mangaupdates",
		Short: "Fetch MangaUpdates series for our works: publication status, volumes, chapters, genres",
		Long: `Fetches the MangaUpdates series that "sync mangadex" tied to our works (their
mangaupdates external_id), stalest first, or the given ids, and merges them:
MangaUpdates is first for a work's status, chapters and volumes
(precedence.go). A series with no crosswalk row is skipped, never matched by
title and never created. MangaUpdates has no "changed since" listing, so
there is no --updated-since; --limit takes the N least recently fetched.`,
		Example: `  anime-scraper sync mangaupdates --limit 500
  anime-scraper sync mangaupdates --ids pb8uwds,55099564912 --dry-run`,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts, err := f.mangaUpdatesOptions()
			if err != nil {
				return err
			}
			a, err := newApp(cmd.Context())
			if err != nil {
				return err
			}
			defer a.Close()
			client := mangaupdates.NewClient(f.perMinute, a.log.Named("MangaUpdates"))
			if f.endpoint != "" {
				client.BaseURL = strings.TrimRight(f.endpoint, "/")
			}
			data := a.catalog.Store.Data
			src := mangaupdates.NewSource(client, func(ctx context.Context, limit int) ([]string, error) {
				return data.SourceIDs(ctx, string(taxonomy.MediaWork), taxonomy.SourceMangaUpdate, limit)
			})
			return runSync(cmd.Context(), a, "MangaUpdates", progress.KindMangaUpdates, src, client, opts)
		},
	}
	cmd.Flags().StringVar(&f.ids, "ids", "", "comma-separated MangaUpdates series ids, slugs (pb8uwds) or series URLs")
	f.common(cmd, mangaupdates.DefaultPerMinute, mangaupdates.MaxPerMinute, "MangaUpdates")
	return cmd
}

func (f *mangaSyncFlags) common(cmd *cobra.Command, def, max int, name string) {
	fl := cmd.Flags()
	fl.IntVar(&f.limit, "limit", 0, "stop after this many of our titles (0: no cap); records that are not ours do not count")
	fl.IntVar(&f.maxRead, "max-read", 0, "stop after reading this many records, ours or not (0: no cap)")
	fl.BoolVar(&f.dryRun, "dry-run", false, "fetch and map, print what would change, write nothing")
	fl.IntVar(&f.perMinute, "per-minute", def, fmt.Sprintf("%s requests a minute (at most %d)", name, max))
	fl.StringVar(&f.endpoint, "endpoint", "", name+" API base URL (tests)")
	_ = fl.MarkHidden("endpoint")
}

func (f mangaSyncFlags) base() (catalog.SyncOptions, error) {
	opts := catalog.SyncOptions{Query: catalog.DiscoverQuery{Kind: taxonomy.MediaWork, Limit: f.limit}, DryRun: f.dryRun, MaxRead: f.maxRead}
	if f.limit < 0 {
		return opts, errors.New("--limit must be 0 or more")
	}
	if f.maxRead < 0 {
		return opts, errors.New("--max-read must be 0 or more")
	}
	return opts, nil
}

func splitIDs(s string) []string {
	var out []string
	for _, id := range strings.Split(s, ",") {
		if id = strings.TrimSpace(id); id != "" {
			out = append(out, id)
		}
	}
	return out
}

func (f mangaSyncFlags) mangaDexOptions(now time.Time) (catalog.SyncOptions, error) {
	opts, err := f.base()
	if err != nil {
		return opts, err
	}
	if (f.ids == "") == (f.updatedSince == "") {
		return opts, errors.New("give exactly one of --ids or --updated-since")
	}
	if f.ids != "" {
		for _, id := range splitIDs(f.ids) {
			id = strings.ToLower(id)
			if !mangadex.ValidID(id) {
				return opts, fmt.Errorf("--ids: %q is not a MangaDex manga id", id)
			}
			opts.IDs = append(opts.IDs, id)
		}
		if len(opts.IDs) == 0 {
			return opts, errors.New("--ids is empty")
		}
		return opts, nil
	}
	since, err := parseSince(f.updatedSince, now)
	if err != nil {
		return opts, err
	}
	opts.Query.UpdatedSince = &since
	return opts, nil
}

func (f mangaSyncFlags) mangaUpdatesOptions() (catalog.SyncOptions, error) {
	opts, err := f.base()
	if err != nil {
		return opts, err
	}
	if f.ids == "" {
		return opts, nil
	}
	for _, id := range splitIDs(f.ids) {
		n, err := mangaupdates.ParseID(id)
		if err != nil {
			return opts, fmt.Errorf("--ids: %w", err)
		}
		opts.IDs = append(opts.IDs, n)
	}
	if len(opts.IDs) == 0 {
		return opts, errors.New("--ids is empty")
	}
	return opts, nil
}

// runSync runs one manga source's sync, reporting each title as a progress
// item of kind, the way sync anilist does.
func runSync(ctx context.Context, a *app, name string, kind progress.Kind, src catalog.Source, client *httpapi.Client, opts catalog.SyncOptions) error {
	mode := ""
	if opts.DryRun {
		mode = " (dry run: nothing is written)"
	}
	what := "crosswalked works"
	switch {
	case len(opts.IDs) > 0:
		what = "ids " + strings.Join(opts.IDs, ",")
	case opts.Query.UpdatedSince != nil:
		what = "manga updated since " + opts.Query.UpdatedSince.UTC().Format(time.RFC3339)
	}
	if opts.Query.Limit > 0 {
		what += fmt.Sprintf(" (at most %d of ours)", opts.Query.Limit)
	}
	if opts.MaxRead > 0 {
		what += fmt.Sprintf(" (reading at most %d)", opts.MaxRead)
	}
	a.log.Info(ctx, "Syncing %s from %s at up to %d requests a minute%s", what, name, client.PerMinute(), mode)
	syncer := a.catalog.Syncer(src)
	sink := progress.NewSink(a.cfg.ProgressConfig.NatsURL, a.cfg.ProgressConfig.Run, a.cfg.ProgressConfig.SubjectPrefix, logger.SinkLog(a.log))
	tracker := newSyncTracker(a.cfg.ProgressConfig.Run, sink, a.log)
	syncer.Progress = syncProgress{tracker: tracker, kind: kind}
	tracker.RunStarted(strings.Join(os.Args[1:], " "), 1)

	sum, err := syncer.Run(ctx, opts)
	a.log.Info(ctx, "%s sync finished: %s", name, sum)
	tracker.RunSummary()
	sink.Flush()
	if err != nil {
		return err
	}
	if sum.Failed > 0 {
		exitCode = 1
	}
	return nil
}
