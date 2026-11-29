package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"os/signal"
	"os/user"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/foxws/lpod/internal/applications"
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

// newVolume returns "lpod volume rm NAME --json" and "lpod volume export
// NAME [--stop] --json".
func newVolume() *cobra.Command {
	return newGroup("volume", "Remove or export a volume", "Usage: lpod volume rm|export NAME --json", newRemove("volume", volumes.Remove), newVolumeExport())
}

// newVolumeExport returns "lpod volume export NAME [--stop] --json", which
// prints the volume's tar archive instead of JSON.
func newVolumeExport() *cobra.Command {
	var stop bool

	command := &cobra.Command{
		Use:         "export NAME --json",
		Short:       "Write a volume's contents to stdout as a tar archive",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{jsonOnly: "true", takesArgs: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			// A signal stops the export, and the applications it stopped
			// still start again...
			ctx, cancel := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
			defer cancel()

			podmanClient, _ := clients()

			var apps volumes.Applications
			if stop {
				apps = applicationSwitch{}
			}

			return volumes.Export(ctx, podmanClient, args[0], apps, cmd.OutOrStdout())
		},
	}

	command.Flags().Bool("json", false, "the archive comes instead of JSON, so a tool can stream it into a file")
	command.Flags().BoolVar(&stop, "stop", false, "stop the applications that use it first, for a consistent copy, and start them again afterwards")

	return command
}

// applicationSwitch stops and starts applications on the host lpod runs on,
// for "lpod volume export --stop".
type applicationSwitch struct{}

// Stop stops every unit of the application app, and waits for them.
func (applicationSwitch) Stop(ctx context.Context, app string) error {
	podmanClient, _ := clients()

	resolved, err := applications.Resolve(ctx, podmanClient, app)
	if err != nil {
		return err
	}

	return actor().Stop(ctx, resolved, true)
}

// Start starts the application app again, or wakes it when it's on
// demand, and waits for it.
func (applicationSwitch) Start(ctx context.Context, app string) error {
	podmanClient, _ := clients()

	resolved, err := applications.Resolve(ctx, podmanClient, app)
	if err != nil {
		return err
	}

	return actor().Start(ctx, resolved, true)
}

// newNetwork returns "lpod network rm NAME --json".
func newNetwork() *cobra.Command {
	return newGroup("network", "Remove a network", "Usage: lpod network rm NAME --json", newRemove("network", networks.Remove))
}

// newSecret returns "lpod secret create NAME --stdin [--json]" and "lpod
// secret rm NAME [--json]", which say what they did as JSON, or a line.
func newSecret() *cobra.Command {
	options := secrets.CreateOptions{Driver: "file"}
	var createJSON, removeJSON bool

	done := func(cmd *cobra.Command, asJSON bool, line string) error {
		if asJSON {
			return contract.Write(cmd.OutOrStdout(), contract.Done())
		}

		_, err := fmt.Fprintln(cmd.OutOrStdout(), line)

		return err
	}

	create := &cobra.Command{
		Use:         "create NAME --stdin",
		Short:       "Create a secret from stdin, so its value never shows in the arguments",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{takesArgs: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			podmanClient, _ := clients()

			if err := secrets.Create(cmd.Context(), podmanClient, args[0], options, cmd.InOrStdin()); err != nil {
				return err
			}

			return done(cmd, createJSON, "Secret "+args[0]+" created.")
		},
	}

	create.Flags().BoolVar(&createJSON, "json", false, "print the result as JSON")
	create.Flags().BoolVar(&options.Stdin, "stdin", false, "read the value from stdin, which is the only way it's read")
	create.Flags().StringVar(&options.Driver, "driver", "file", "where Podman keeps it: file, pass or shell")
	create.Flags().BoolVar(&options.Replace, "replace", false, "replace a secret of that name")

	remove := &cobra.Command{
		Use:         "rm NAME",
		Short:       "Remove a secret",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{takesArgs: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			podmanClient, _ := clients()

			if err := secrets.Remove(cmd.Context(), podmanClient, args[0]); err != nil {
				return err
			}

			return done(cmd, removeJSON, "Secret "+args[0]+" removed.")
		},
	}

	remove.Flags().BoolVar(&removeJSON, "json", false, "print the result as JSON")

	secret := &cobra.Command{
		Use:   "secret",
		Short: "Create or remove a secret",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return errors.New("Usage: lpod secret create NAME [--driver file|pass|shell] [--replace] --stdin [--json]") //nolint:staticcheck // printed as it is
		},
	}

	secret.Flags().Bool("json", false, "print the result as JSON")
	secret.AddCommand(create, remove)

	return secret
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
