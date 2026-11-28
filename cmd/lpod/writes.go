package main

import (
	"context"
	"errors"
	"os/exec"
	"os/user"

	"github.com/spf13/cobra"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/networks"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/secrets"
	"github.com/foxws/lpod/internal/settings"
	"github.com/foxws/lpod/internal/volumes"
)

// newRemove returns "lpod KIND rm NAME --json", which runs remove.
func newRemove(kind string, remove func(context.Context, podman.Client, string) error) *cobra.Command {
	command := &cobra.Command{
		Use:         "rm NAME --json",
		Short:       "Remove a " + kind,
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{jsonOnly: "true", takesArgs: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			podmanClient, _ := clients()

			if err := remove(cmd.Context(), podmanClient, args[0]); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	command.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")

	return command
}

// newGroup returns "lpod NAME", a --json command that only has
// subcommands, and prints usage when it's run on its own.
func newGroup(name, short, usage string, subcommands ...*cobra.Command) *cobra.Command {
	group := &cobra.Command{
		Use:         name,
		Short:       short,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{jsonOnly: "true"},
		RunE: func(*cobra.Command, []string) error {
			return errors.New(usage)
		},
	}

	group.Flags().Bool("json", false, "print the result as JSON")
	group.AddCommand(subcommands...)

	return group
}

// newVolume returns "lpod volume rm NAME --json". "lpod volume export" is
// still the bash script's.
func newVolume() *cobra.Command {
	return newGroup("volume", "Remove a volume", "Usage: lpod volume rm|export NAME --json", newRemove("volume", volumes.Remove))
}

// newNetwork returns "lpod network rm NAME --json".
func newNetwork() *cobra.Command {
	return newGroup("network", "Remove a network", "Usage: lpod network rm NAME --json", newRemove("network", networks.Remove))
}

// newSecret returns "lpod secret create NAME --stdin --json" and "lpod
// secret rm NAME --json". Without --json, they're still the bash
// script's.
func newSecret() *cobra.Command {
	options := secrets.CreateOptions{Driver: "file"}

	create := &cobra.Command{
		Use:         "create NAME --stdin --json",
		Short:       "Create a secret from stdin, so its value never shows in the arguments",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{jsonOnly: "true", takesArgs: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			podmanClient, _ := clients()

			if err := secrets.Create(cmd.Context(), podmanClient, args[0], options, cmd.InOrStdin()); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	create.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	create.Flags().BoolVar(&options.Stdin, "stdin", false, "read the value from stdin, which is the only way it's read")
	create.Flags().StringVar(&options.Driver, "driver", "file", "where Podman keeps it: file, pass or shell")
	create.Flags().BoolVar(&options.Replace, "replace", false, "replace a secret of that name")

	remove := newRemove("secret", secrets.Remove)

	return newGroup("secret", "Create or remove a secret", "Usage: lpod secret create NAME [--driver file|pass|shell] [--replace] --stdin [--json]", create, remove)
}

// newSettingsSet returns "lpod settings set --json [--auto-update on|off]
// [--schedule ONCALENDAR] [--rollback on|off] [--linger on|off]".
func newSettingsSet() *cobra.Command {
	var autoUpdate, schedule, rollback, linger string

	command := &cobra.Command{
		Use:         "set --json",
		Short:       "Change when auto-update runs, whether it rolls back, and lingering",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{jsonOnly: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			options := settings.Options{Schedule: schedule}

			for _, flag := range []struct {
				name, value string
				to          **bool
			}{{"--auto-update", autoUpdate, &options.AutoUpdate}, {"--rollback", rollback, &options.Rollback}, {"--linger", linger, &options.Linger}} {
				if !cmd.Flags().Changed(flag.name[2:]) {
					continue
				}

				value, err := settings.OnOff(flag.name, flag.value)
				if err != nil {
					return err
				}

				*flag.to = value
			}

			if cmd.Flags().Changed("schedule") && schedule == "" {
				return errors.New(`--schedule takes a systemd OnCalendar expression, such as daily or "Mon..Fri 04:00".`) //nolint:staticcheck // printed as it is
			}

			podmanClient, systemdClient := clients()

			// The rollback drop-in runs podman by its path, as systemd
			// doesn't search the PATH the way a shell does...
			podmanPath, _ := exec.LookPath(podmanClient.Binary)

			if err := settings.Set(cmd.Context(), settings.System(systemdClient, rootful(), username), options, podmanPath); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	command.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	command.Flags().StringVar(&autoUpdate, "auto-update", "", "run podman auto-update on its timer: on or off")
	command.Flags().StringVar(&schedule, "schedule", "", `when it runs, as a systemd OnCalendar expression, such as daily or "Mon..Fri 04:00"`)
	command.Flags().StringVar(&rollback, "rollback", "", "roll back a container whose update fails to start: on or off")
	command.Flags().StringVar(&linger, "linger", "", "keep your services running after you log out: on or off")

	return command
}

// username is the name of the user lpod runs as.
func username() (string, error) {
	current, err := user.Current()
	if err != nil {
		return "", err
	}

	return current.Username, nil
}
