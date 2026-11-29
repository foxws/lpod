package main

import (
	"github.com/spf13/cobra"

	"github.com/foxws/lpod/internal/runner"
	"github.com/foxws/lpod/internal/selfupdate"
)

// newSelfUpdate returns "lpod self-update [VERSION|BRANCH] [--json]", which
// "lpod self-upgrade" and "lpod upgrade" are too.
func newSelfUpdate() *cobra.Command {
	var asJSON bool

	command := &cobra.Command{
		Use:     "self-update [VERSION|BRANCH]",
		Aliases: []string{"self-upgrade", "upgrade"},
		Short:   "Upgrade lpod in place: to the latest release, a release such as v4.3.0, or a branch such as main",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}

			target, err := selfupdate.Parse(name, selfupdate.Repository, selfupdate.Raw)
			if err != nil {
				return err
			}

			dir, err := selfupdate.Dir()
			if err != nil {
				return err
			}

			updater := selfupdate.Updater{Run: runner.Exec, Stream: runner.Stream, Dir: dir}

			return updater.Update(cmd.Context(), target, asJSON, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}

	command.Flags().BoolVar(&asJSON, "json", false, "send the installer's output to stderr, and print the new lpod's version --json")

	return command
}
