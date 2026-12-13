package commands

import (
	"strconv"
	"time"

	"github.com/spf13/cobra"
	"github.com/weeb-vip/anime-scraper-go/internal/scraper"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist"
)

// seasonal -s SUMMER_2025 [-h] [-l N] [-D data]
func newSeasonalCmd() *cobra.Command {
	var (
		season, data string
		limit        int
		headless     bool
	)
	cmd := &cobra.Command{
		Use:   "seasonal",
		Short: "Scrape seasonal anime from MyAnimeList",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := newApp(cmd.Context())
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := cmd.Context()
			if season == "" {
				a.log.Error(ctx, "Season parameter is required. Use format like SUMMER_2025")
				return nil
			}
			if !myanimelist.IsValidSeasonYear(season) {
				a.log.Error(ctx, "Invalid season format: %s. Use format like SUMMER_2025, WINTER_2024, etc.", season)
				return nil
			}
			a.log.Info(ctx, "Starting seasonal scraping for %s", season)
			dataTypes := parseData(a, data)
			if len(dataTypes) > 0 {
				a.log.Info(ctx, "Scraping only: %s (+ main)", joinComma(dataTypes))
			}
			if err := a.scraper.ScrapeSeasonal(ctx, scraper.RunOptions{Concurrency: defaultLimit(limit, 50), Headless: headless, DataTypes: dataTypes}, season); err != nil {
				a.log.Error(ctx, "Error during seasonal scraping: %v", err)
				return nil
			}
			a.log.Info(ctx, "Completed seasonal scraping for %s", season)
			return nil
		},
	}
	noHelpShorthand(cmd)
	f := cmd.Flags()
	f.StringVarP(&season, "season", "s", "", "Season to scrape (e.g., SUMMER_2025, WINTER_2024)")
	f.BoolVarP(&headless, "headless", "h", false, "Run headless")
	f.IntVarP(&limit, "limit", "l", 0, "Pages loaded at once, not a cap on how many anime are scraped (default 50)")
	dataFlag(cmd, &data)
	return cmd
}

// year [year|current] [-h] [-l N] [-D data]
func newYearCmd() *cobra.Command {
	var (
		data     string
		limit    int
		headless bool
	)
	cmd := &cobra.Command{
		Use:   "year [year]",
		Short: `Re-scrape every anime airing in a year. Takes a year or "current" (the default), e.g. year 2026`,
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := newApp(cmd.Context())
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := cmd.Context()

			// Absent and "current" both mean this year in UTC, so a cron can
			// pass a fixed argument and still roll over every January.
			year := time.Now().UTC().Year()
			if len(args) == 1 && args[0] != "current" {
				y, err := strconv.Atoi(args[0])
				if err != nil || y < 1900 || y > 2100 {
					a.log.Error(ctx, "Invalid year: %s. Pass a year like 2026, 'current', or nothing at all for the current year.", args[0])
					return nil
				}
				year = y
			}
			dataTypes := parseData(a, data)
			if len(dataTypes) > 0 {
				a.log.Info(ctx, "Scraping only: %s (+ main)", joinComma(dataTypes))
			}
			if err := a.scraper.ScrapeYear(ctx, scraper.RunOptions{Concurrency: defaultLimit(limit, 50), Headless: headless, DataTypes: dataTypes}, year); err != nil {
				a.log.Error(ctx, "Error during yearly re-scrape of %d: %v", year, err)
				// Fail the pod so a broken run shows in the CronJob's history.
				exitCode = 1
			}
			return nil
		},
	}
	noHelpShorthand(cmd)
	f := cmd.Flags()
	f.BoolVarP(&headless, "headless", "h", false, "Run headless")
	f.IntVarP(&limit, "limit", "l", 0, "Pages loaded at once, not a cap on how many anime are scraped (default 50)")
	dataFlag(cmd, &data)
	return cmd
}
