// Package commands is the CLI: the Node scraper's commands, names and flags,
// so the same CronJobs and admin-panel triggers run it unchanged.
package commands

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
)

// exitCode is set by a command that wants the process to fail without cobra
// printing usage (Node's process.exitCode = 1).
var exitCode int

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "anime-scraper",
		Short:         "Scrapes anime, manga, characters and staff from MyAnimeList",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(
		newScrapeCmd(),
		newCollectCmd(),
		newSeasonalCmd(),
		newYearCmd(),
		newItemsCmd(),
		newDeduplicateCmd(),
		newValidateCmd(),
		newMigrateCmd(),
		newSyncCmd(),
		newBackfillTagsCmd(),
		newTaxonomyCmd(),
	)
	return root
}

// legacyShortFlags are the Node CLI's two-letter short flags, which pflag
// cannot declare. They are rewritten to their long forms before parsing.
var legacyShortFlags = map[string]string{
	"-cs": "--csite",
	"-cl": "--climit",
	"-ch": "--cheadless",
}

func rewriteLegacyFlags(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		if long, ok := legacyShortFlags[a]; ok {
			out[i] = long
			continue
		}
		out[i] = a
	}
	return out
}

// Execute runs the CLI and returns the process exit code.
func Execute(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	root := newRootCmd()
	root.SetArgs(rewriteLegacyFlags(args))
	if err := root.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return exitCode
}

// noHelpShorthand frees -h for --headless, as in the Node CLI: help stays
// available as --help.
func noHelpShorthand(cmd *cobra.Command) {
	cmd.Flags().Bool("help", false, "help for "+cmd.Name())
}
