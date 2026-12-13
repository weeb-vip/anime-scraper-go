package commands

import (
	"context"

	"github.com/spf13/cobra"
	"github.com/weeb-vip/anime-scraper-go/internal/scraper"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist"
)

// scrape [-s site] [-l limit] [-f file] [-e exclude-file] [-h] [-n] [-d days] [-D data]
func newScrapeCmd() *cobra.Command {
	var (
		site, file, excludeFile, data string
		limit, days                   int
		headless, onlyNew             bool
	)
	cmd := &cobra.Command{
		Use:   "scrape [urls...]",
		Short: "Scrape anime pages: every recorded MAL link, only new ones (-n), or a file of URLs (-f)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if site == "" {
				return nil
			}
			a, err := newApp(cmd.Context())
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := cmd.Context()

			a.log.Info(ctx, "scape site: %s", site)
			dataTypes := parseData(a, data)
			if len(dataTypes) > 0 {
				a.log.Info(ctx, "Scraping only: %s (+ main)", joinComma(dataTypes))
			}
			switch site {
			case "anidb":
				return scrapeAnidb(a)
			case "myanimelist":
			default:
				a.log.Error(ctx, "Site %s not found", site)
				return nil
			}

			sel := scraper.AnimeSelection{OnlyNew: onlyNew, Days: days}
			// URLs as arguments: what the admin panel's "scrape these titles"
			// sends. (The Node scraper ignored them and scraped every anime.)
			if len(args) > 0 {
				sel.URLs = args
			}
			if file != "" {
				if sel.URLs, err = readURLFile(file); err != nil {
					return err
				}
			}
			if excludeFile != "" {
				if sel.Excluded, err = readLines(excludeFile); err != nil {
					return err
				}
			}
			return a.scraper.ScrapeMyAnimeList(ctx, scraper.RunOptions{
				Concurrency: defaultLimit(limit, 5),
				Headless:    headless,
				DataTypes:   dataTypes,
			}, sel)
		},
	}
	noHelpShorthand(cmd)
	f := cmd.Flags()
	f.StringVarP(&site, "site", "s", "", "What site to scrape")
	f.IntVarP(&limit, "limit", "l", 0, "How many pages to scrape concurrently (default 5)")
	f.StringVarP(&file, "file", "f", "", "Urls from json file (array)")
	f.StringVarP(&excludeFile, "exclude-file", "e", "", "Urls to skip, one per line")
	f.BoolVarP(&headless, "headless", "h", false, "Run headless")
	f.BoolVarP(&onlyNew, "new", "n", false, "Scrape only new anime")
	f.IntVarP(&days, "days", "d", 0, "With -n: links added in the last N days (default 1)")
	dataFlag(cmd, &data)

	cmd.AddCommand(newScrapeNewCmd(), newScrapeMangaCmd())
	return cmd
}

// scrape new --csite myanimelist [--climit N] [--cheadless]: reads MAL's
// "just added" pages and records the links (the nightly discovery step).
func newScrapeNewCmd() *cobra.Command {
	var (
		site     string
		limit    int
		headless bool
	)
	cmd := &cobra.Command{
		Use:   "new",
		Short: "Collect newly added anime links from MyAnimeList",
		RunE: func(cmd *cobra.Command, args []string) error {
			if site == "" {
				return nil
			}
			a, err := newApp(cmd.Context())
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := cmd.Context()
			a.log.Info(ctx, "scape site2: %s", site)
			switch site {
			case "anidb":
				return scrapeAnidb(a)
			case "myanimelist":
				a.log.Info(ctx, "starting scrape")
				return a.scraper.CollectNewlyAdded(ctx, scraper.RunOptions{Concurrency: defaultLimit(limit, 5), Headless: headless})
			}
			a.log.Error(ctx, "Site %s not found", site)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&site, "csite", "", "What site to scrape (short: -cs)")
	f.IntVar(&limit, "climit", 0, "Limit the number of pages loaded at once (short: -cl)")
	f.BoolVar(&headless, "cheadless", false, "Run headless (short: -ch)")
	return cmd
}

// scrape manga [urls...] [--file f] [--site myanimelist] [--limit N] [--headless] [-D data]
func newScrapeMangaCmd() *cobra.Command {
	var (
		site, file, data string
		limit            int
		headless         bool
	)
	cmd := &cobra.Command{
		Use:   "manga [urls...]",
		Short: "Scrape MyAnimeList manga pages into works (default: every recorded manga link)",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := newApp(cmd.Context())
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := cmd.Context()

			dataTypes := mangaDataTypes(ctx, a, parseData(a, data))
			if len(dataTypes) > 0 {
				a.log.Info(ctx, "Scraping only: %s (+ main)", joinComma(dataTypes))
			}

			urls := args
			if file != "" {
				if urls, err = readURLFile(file); err != nil {
					return err
				}
			}
			if site == "" {
				site = "myanimelist"
			}
			if site != "myanimelist" {
				a.log.Error(ctx, "Site %s has no manga pages to scrape", site)
				return nil
			}
			return a.scraper.ScrapeMyAnimeListManga(ctx, scraper.RunOptions{
				Concurrency: defaultLimit(limit, 5),
				Headless:    headless,
				DataTypes:   dataTypes,
			}, urls)
		},
	}
	f := cmd.Flags()
	f.StringVar(&file, "file", "", "JSON file holding an array of MyAnimeList manga URLs")
	f.StringVar(&site, "site", "", "What site to scrape (only myanimelist)")
	f.IntVar(&limit, "limit", 0, "How many pages to scrape concurrently")
	f.BoolVar(&headless, "headless", false, "Run headless")
	f.StringVarP(&data, "data", "D", "",
		"Comma-separated data to scrape: main, characters. 'main' (metadata) is always scraped; --data main skips the characters crawl. Defaults to all. 'episodes' is accepted and ignored (manga have none)")
	return cmd
}

// mangaDataTypes drops "episodes" from a manga run's --data: manga pages have
// no episode crawl, so it is accepted (scraper-api and the anime commands
// share the value list) but means nothing. Only "episodes" given is the same
// as "main": metadata only, not "everything".
func mangaDataTypes(ctx context.Context, a *app, types []string) []string {
	if len(types) == 0 {
		return nil
	}
	out := make([]string, 0, len(types))
	for _, t := range types {
		if t == myanimelist.DataEpisodes {
			a.log.Info(ctx, "Ignoring --data episodes: manga have no episodes")
			continue
		}
		out = append(out, t)
	}
	if len(out) == 0 {
		out = append(out, myanimelist.DataMain)
	}
	return out
}

func defaultLimit(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}

func joinComma(v []string) string {
	out := ""
	for i, s := range v {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}

// scrapeAnidb: the Node scraper's AniDB path never scraped anything (its
// collector waited ~6 days and stored nothing). Said plainly here instead.
func scrapeAnidb(a *app) error {
	a.log.Warn(context.Background(), "AniDB scraping is not implemented; nothing to do")
	return nil
}
