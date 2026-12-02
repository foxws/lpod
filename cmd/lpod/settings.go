package main

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/foxws/lpod/internal/config"
	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/settings"
)

// newSettings returns "lpod settings --json", with "lpod settings set
// --json" under it.
func newSettings() *cobra.Command {
	command := &cobra.Command{
		Use:   "settings --json",
		Short: "Show when auto-update runs, whether it rolls back, lingering and the Quadlet directory",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// A config lpod can't read is said first, as the commands it
			// protects would say it...
			conf, err := config.Load(os.Getenv, rootful())
			if err != nil {
				return err
			}

			_, systemdClient := clients()
			machine := settings.System(systemdClient, rootful(), username)

			shown := settings.Show(cmd.Context(), machine)
			shown.Settings.Protect = conf.Protect

			return contract.Write(cmd.OutOrStdout(), shown)
		},
	}

	command.Flags().Bool("json", false, "print them as JSON, which is the only way it prints them")
	command.AddCommand(newSettingsSet())

	return command
}
