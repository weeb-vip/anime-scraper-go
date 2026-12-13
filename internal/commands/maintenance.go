package commands

import (
	"github.com/spf13/cobra"
	"github.com/weeb-vip/anime-scraper-go/db"
)

func newDeduplicateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "deduplicate",
		Short: "Deduplicate the data",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := newApp(cmd.Context())
			if err != nil {
				return err
			}
			defer a.Close()
			return a.dedupe.Deduplicate(cmd.Context())
		},
	}
}

func newValidateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "validate",
		Short: "Validate anime data integrity and check for orphaned records",
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := newApp(cmd.Context())
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := cmd.Context()
			a.log.Info(ctx, "Starting anime data integrity validation...")
			report, err := a.anime.ValidateIntegrity(ctx)
			if err != nil {
				a.log.Error(ctx, "Error during validation: %v", err)
				return nil
			}
			a.log.Info(ctx, "Anime Data Integrity Report:")
			a.log.Info(ctx, "- Total Anime: %d", report.Total)
			a.log.Info(ctx, "- Properly Linked: %d", report.Linked)
			a.log.Info(ctx, "- Orphaned (No MyAnimeList Link): %d", len(report.Orphaned))
			if len(report.Orphaned) == 0 {
				a.log.Info(ctx, "All anime records are properly linked to MyAnimeList!")
				return nil
			}
			a.log.Warn(ctx, "Found %d orphaned anime records!", len(report.Orphaned))
			a.log.Info(ctx, "Orphaned anime:")
			for i, an := range report.Orphaned {
				title := "Unknown"
				switch {
				case an.TitleEn != nil && *an.TitleEn != "":
					title = *an.TitleEn
				case an.TitleJp != nil && *an.TitleJp != "":
					title = *an.TitleJp
				}
				a.log.Info(ctx, "  %d. %s (ID: %s)", i+1, title, an.ID)
			}
			a.log.Warn(ctx, "These anime records exist without MyAnimeList links and should be investigated.")
			return nil
		},
	}
}

func newMigrateCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "migrate", Short: "Database migration commands"}
	cmd.AddCommand(
		&cobra.Command{Use: "up", Short: "Run migrations up", RunE: func(*cobra.Command, []string) error { return db.MigrateUp() }},
		&cobra.Command{Use: "down", Short: "Run migrations down", RunE: func(*cobra.Command, []string) error { return db.MigrateDown() }},
	)
	return cmd
}
