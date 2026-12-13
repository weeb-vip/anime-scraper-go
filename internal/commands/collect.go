package commands

import (
	"github.com/spf13/cobra"
	"github.com/weeb-vip/anime-scraper-go/internal/scraper"
)

// collect -s myanimelist [-l N] [-h]: walk MAL's anime ranking, recording links.
func newCollectCmd() *cobra.Command {
	var (
		site     string
		limit    int
		headless bool
	)
	cmd := &cobra.Command{
		Use:   "collect",
		Short: "Collect links to scrape later",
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
			switch site {
			case "anidb":
				a.log.Info(ctx, "will collect anidb")
				return scrapeAnidb(a)
			case "myanimelist":
				a.log.Info(ctx, "will collect myanimelist")
				return a.scraper.CollectMyAnimeList(ctx, scraper.RunOptions{Concurrency: defaultLimit(limit, 5), Headless: headless})
			}
			a.log.Error(ctx, "Site %s not found", site)
			return nil
		},
	}
	noHelpShorthand(cmd)
	f := cmd.Flags()
	f.StringVarP(&site, "site", "s", "", "What site to collect from")
	f.IntVarP(&limit, "limit", "l", 0, "How many pages to load concurrently (default 5)")
	f.BoolVarP(&headless, "headless", "h", false, "Run headless")
	cmd.AddCommand(newCollectMangaCmd())
	return cmd
}

// collect manga [--site myanimelist] [--limit N] [--headless] [--pages N]
func newCollectMangaCmd() *cobra.Command {
	var (
		site         string
		limit, pages int
		headless     bool
	)
	cmd := &cobra.Command{
		Use:   "manga",
		Short: "Collect MyAnimeList manga links, including unadapted ones",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := newApp(cmd.Context())
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := cmd.Context()
			if site == "" {
				site = "myanimelist"
			}
			if site != "myanimelist" {
				a.log.Error(ctx, "Site %s has no manga ranking to collect", site)
				return nil
			}
			return a.scraper.CollectMyAnimeListManga(ctx, scraper.RunOptions{Concurrency: defaultLimit(limit, 5), Headless: headless}, pages)
		},
	}
	f := cmd.Flags()
	f.StringVar(&site, "site", "", "What site to collect from (only myanimelist)")
	f.IntVar(&limit, "limit", 0, "How many pages to crawl concurrently")
	f.BoolVar(&headless, "headless", false, "Run headless")
	f.IntVar(&pages, "pages", 0, "How many ranking pages to walk (50 manga each, default 1700)")
	return cmd
}
