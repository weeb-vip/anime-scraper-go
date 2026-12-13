package commands

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog"
	"github.com/weeb-vip/anime-scraper-go/internal/catalog/anilist"
	"github.com/weeb-vip/anime-scraper-go/internal/logger"
	"github.com/weeb-vip/anime-scraper-go/internal/progress"
	"github.com/weeb-vip/anime-scraper-go/internal/taxonomy"
)

func newSyncCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Sync titles from another catalog source into anime and work",
	}
	cmd.AddCommand(newSyncAniListCmd())
	cmd.AddCommand(newSyncMangaDexCmd(), newSyncMangaUpdatesCmd())
	return cmd
}

type syncFlags struct {
	kind, season, ids, updatedSince, endpoint string
	limit, perMinute, year                    int
	dryRun, all, fromCatalog, includeMatched  bool
}

// --year bounds: AniList's start dates go back past 1900; announced titles
// reach a few years ahead (the full walk's last year window, startWindows).
const (
	minYear       = 1900
	maxYearsAhead = 3
)

func newSyncAniListCmd() *cobra.Command {
	var f syncFlags
	cmd := &cobra.Command{
		Use:   "anilist",
		Short: "Fetch titles from AniList, match them to ours and merge them field by field",
		Example: `  anime-scraper sync anilist --season WINTER_2027
  anime-scraper sync anilist --kind manga --ids 30002,30013
  anime-scraper sync anilist --updated-since 7d --limit 500 --dry-run
  anime-scraper sync anilist --kind manga --all
  anime-scraper sync anilist --year 2027
  anime-scraper sync anilist --kind manga --from-catalog`,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts, err := f.options(time.Now())
			if err != nil {
				return err
			}
			a, err := newApp(cmd.Context())
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := cmd.Context()
			if f.fromCatalog {
				unmatchedBy := taxonomy.SourceAniList
				if f.includeMatched {
					unmatchedBy = ""
				}
				ids, err := a.catalog.Store.Data.MalIDs(ctx, string(opts.Query.Kind), unmatchedBy)
				if err != nil {
					return fmt.Errorf("listing our MAL ids: %w", err)
				}
				opts.Query.MalIDs = ids
			}

			client := anilist.NewClient(f.perMinute, a.log.Named("AniList"))
			if f.endpoint != "" {
				client.Endpoint = f.endpoint
			}
			src := anilist.NewSource(client)
			syncer := a.catalog.Syncer(src)

			mode := ""
			if opts.DryRun {
				mode = " (dry run: nothing is written)"
			}
			a.log.Info(ctx, "Syncing %s from AniList at up to %d requests a minute%s", describeSync(f, opts), client.PerMinute(), mode)
			sink := progress.NewSink(a.cfg.ProgressConfig.NatsURL, a.cfg.ProgressConfig.Run, a.cfg.ProgressConfig.SubjectPrefix, logger.SinkLog(a.log))
			tracker := newSyncTracker(a.cfg.ProgressConfig.Run, sink, a.log)
			syncer.Progress = syncProgress{tracker: tracker, kind: progress.KindAniList}
			tracker.RunStarted(strings.Join(os.Args[1:], " "), 1)

			if f.fromCatalog && len(opts.Query.MalIDs) == 0 {
				a.log.Info(ctx, "No %s of ours to look up on AniList", opts.Query.Kind)
				tracker.RunSummary()
				sink.Flush()
				return nil
			}
			sum, err := syncer.Run(ctx, opts)
			a.log.Info(ctx, "AniList sync finished: %s", sum)
			if p := src.Problems(); !p.Empty() {
				// Left out, not failed titles: rerun the same sync for them.
				a.log.Warn(ctx, "AniList sync left titles out: %s", p)
				exitCode = 1
			}
			tracker.RunSummary()
			sink.Flush()
			if err != nil {
				return err
			}
			if sum.Failed > 0 {
				exitCode = 1
			}
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.kind, "kind", "anime", "anime or manga")
	fl.StringVar(&f.season, "season", "", "a season to sync, e.g. WINTER_2027 (anime only)")
	fl.IntVar(&f.year, "year", 0, "sync the titles of --kind that started in this year, e.g. 2027")
	fl.StringVar(&f.ids, "ids", "", "comma-separated AniList ids to sync")
	fl.StringVar(&f.updatedSince, "updated-since", "", "sync what AniList changed in this window (7d, 12h) or since a date (2026-12-01)")
	fl.BoolVar(&f.all, "all", false, "sync every AniList title of --kind, walked by start date past AniList's 5,000-result cap")
	fl.BoolVar(&f.fromCatalog, "from-catalog", false, "sync the AniList titles of our own MAL ids (only titles not yet matched to AniList, unless --include-matched)")
	fl.BoolVar(&f.includeMatched, "include-matched", false, "with --from-catalog: every MAL id of ours, matched to AniList or not")
	fl.IntVar(&f.limit, "limit", 0, "sync at most this many titles (0: no cap)")
	fl.BoolVar(&f.dryRun, "dry-run", false, "fetch and map, print what would change, write nothing")
	fl.IntVar(&f.perMinute, "per-minute", anilist.DefaultPerMinute, fmt.Sprintf("AniList requests a minute (at most %d)", anilist.MaxPerMinute))
	fl.StringVar(&f.endpoint, "endpoint", "", "AniList GraphQL endpoint (tests)")
	_ = fl.MarkHidden("endpoint")
	return cmd
}

func (f syncFlags) options(now time.Time) (catalog.SyncOptions, error) {
	var opts catalog.SyncOptions
	switch strings.ToLower(f.kind) {
	case "anime":
		opts.Query.Kind = taxonomy.MediaAnime
	case "manga", "work":
		opts.Query.Kind = taxonomy.MediaWork
	default:
		return opts, fmt.Errorf("--kind %q: want anime or manga", f.kind)
	}
	given := 0
	for _, v := range []bool{f.season != "", f.year != 0, f.ids != "", f.updatedSince != "", f.all, f.fromCatalog} {
		if v {
			given++
		}
	}
	if given != 1 {
		return opts, errors.New("give exactly one of --season, --year, --ids, --updated-since, --all or --from-catalog")
	}
	if f.includeMatched && !f.fromCatalog {
		return opts, errors.New("--include-matched goes with --from-catalog")
	}
	if f.limit < 0 {
		return opts, errors.New("--limit must be 0 or more")
	}
	opts.Query.Limit = f.limit
	opts.DryRun = f.dryRun

	switch {
	case f.all:
		opts.Query.All = true
	case f.year != 0:
		if f.year < minYear || f.year > now.Year()+maxYearsAhead {
			return opts, fmt.Errorf("--year %d: want %d to %d", f.year, minYear, now.Year()+maxYearsAhead)
		}
		opts.Query.Year = f.year
	case f.fromCatalog:
		// The MAL ids are read from the database once it is open.
	case f.season != "":
		if _, _, err := anilist.ParseSeason(f.season); err != nil {
			return opts, err
		}
		if opts.Query.Kind == taxonomy.MediaWork {
			return opts, errors.New("--season is for anime only")
		}
		opts.Query.Season = strings.ToUpper(f.season)
	case f.ids != "":
		for _, id := range strings.Split(f.ids, ",") {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			if _, err := strconv.Atoi(id); err != nil {
				return opts, fmt.Errorf("--ids: %q is not a number", id)
			}
			opts.IDs = append(opts.IDs, id)
		}
		if len(opts.IDs) == 0 {
			return opts, errors.New("--ids is empty")
		}
	default:
		since, err := parseSince(f.updatedSince, now)
		if err != nil {
			return opts, err
		}
		opts.Query.UpdatedSince = &since
	}
	return opts, nil
}

// parseSince reads "7d", "12h", "90m" (a window back from now) or a date.
func parseSince(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if strings.HasSuffix(s, "d") {
		if n, err := strconv.Atoi(strings.TrimSuffix(s, "d")); err == nil && n > 0 {
			return now.AddDate(0, 0, -n), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(-d), nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("--updated-since %q: want a window like 7d or 12h, or a date like 2026-12-01", s)
}

func describeSync(f syncFlags, opts catalog.SyncOptions) string {
	what := string(opts.Query.Kind)
	switch {
	case opts.Query.Season != "":
		what += " of " + opts.Query.Season
	case len(opts.IDs) > 0:
		what += " ids " + strings.Join(opts.IDs, ",")
	case opts.Query.UpdatedSince != nil:
		what += " updated since " + opts.Query.UpdatedSince.UTC().Format(time.RFC3339)
	case opts.Query.All:
		what = "every " + what + " (by start date)"
	case opts.Query.Year != 0:
		what += fmt.Sprintf(" starting in %d", opts.Query.Year)
	case f.fromCatalog:
		which := "not yet matched to AniList"
		if f.includeMatched {
			which = "matched or not"
		}
		what += fmt.Sprintf(" of ours by MAL id (%d ids, %s)", len(opts.Query.MalIDs), which)
	}
	if opts.Query.Limit > 0 {
		what += fmt.Sprintf(" (at most %d)", opts.Query.Limit)
	}
	return what
}
