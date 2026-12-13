package commands

import (
	"github.com/spf13/cobra"
)

func newTaxonomyCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "taxonomy", Short: "Tag taxonomy maintenance"}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "load",
			Short: "Load tags and aliases from the built-in tags.yaml that the database lacks",
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := newApp(cmd.Context())
				if err != nil {
					return err
				}
				defer a.Close()
				ctx := cmd.Context()
				res, err := a.taxonomy.LoadSeed(ctx)
				if err != nil {
					return err
				}
				a.log.Info(ctx, "Tag seed loaded: %s", res)
				return nil
			},
		},
		&cobra.Command{
			Use:   "retag",
			Short: "Re-derive every title's tags from its source tags and the aliases",
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := newApp(cmd.Context())
				if err != nil {
					return err
				}
				defer a.Close()
				ctx := cmd.Context()
				n, err := a.taxonomy.RetagAll(ctx)
				if err != nil {
					return err
				}
				a.log.Info(ctx, "Retagged %d titles", n)
				return nil
			},
		},
	)
	return cmd
}
