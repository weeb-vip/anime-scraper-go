package commands

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/weeb-vip/anime-scraper-go/internal/scraper"
	"github.com/weeb-vip/anime-scraper-go/internal/sources/myanimelist"
)

// items <items...> [-h] [-l N] [-D data]: run the given pages of any kind,
// each a MAL URL or a JSON object with the data it was first queued with.
// This is what a retry from the admin panel runs.
func newItemsCmd() *cobra.Command {
	var (
		data     string
		limit    int
		headless bool
	)
	cmd := &cobra.Command{
		Use: "items <items...>",
		Short: "Scrape the given pages, of any kind: anime, cast and episode lists, characters, voice actors, manga. " +
			"Each argument is a MAL URL or a JSON object with the url and the data the page was first queued with.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := newApp(cmd.Context())
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := cmd.Context()

			var specs []scraper.ItemSpec
			for _, arg := range args {
				spec, err := scraper.ParseItemSpec(arg)
				if err != nil {
					a.log.Warn(ctx, "Skipping item: %v", err)
					continue
				}
				specs = append(specs, spec)
			}
			if len(specs) == 0 {
				a.log.Error(ctx, "No items to scrape.")
				exitCode = 1
				return nil
			}
			if len(specs) > scraper.MaxItems {
				a.log.Error(ctx, "At most %d items per run; got %d.", scraper.MaxItems, len(specs))
				exitCode = 1
				return nil
			}
			// Unknown --data values are dropped silently here, as in Node.
			dataTypes, _ := myanimelist.ParseDataFlag(data)
			if err := a.scraper.ScrapeItems(ctx, scraper.RunOptions{Concurrency: defaultLimit(limit, 1), Headless: headless, DataTypes: dataTypes}, specs); err != nil {
				a.log.Error(ctx, "Error re-running items: %v", err)
				exitCode = 1
			}
			return nil
		},
	}
	noHelpShorthand(cmd)
	f := cmd.Flags()
	f.BoolVarP(&headless, "headless", "h", false, "Run headless")
	f.IntVarP(&limit, "limit", "l", 0, "Pages loaded at once (default 1)")
	f.StringVarP(&data, "data", "D", "", fmt.Sprintf("Follow-ups an anime queues: %s. Defaults to all.", joinComma(myanimelist.AllDataTypes)))
	return cmd
}
