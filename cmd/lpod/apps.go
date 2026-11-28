package main

import (
	"fmt"
	"os"
	"slices"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/foxws/lpod/internal/applications"
	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/journal"
	"github.com/foxws/lpod/internal/ondemand"
	"github.com/foxws/lpod/internal/quadlet"
	"github.com/foxws/lpod/internal/routes"
	"github.com/foxws/lpod/internal/runner"
	"github.com/foxws/lpod/internal/systemd"
	"github.com/foxws/lpod/internal/timers"
)

// appCommand is the hidden command the application commands run as, such
// as "lpod demo status --json" as "lpod _app status demo --json". No
// application is named "_app", since a name starts with a letter or digit.
const appCommand = "_app"

// appActions are the actions of "lpod APP ACTION --json" lpod answers in
// Go, with their subcommands that are still the bash script's, such as
// "lpod APP files write". The other actions are the bash script's too.
var appActions = map[string][]string{
	"status": nil,
	"files":  {"write", "remove"},
	"logs":   nil,
	"timers": {"set", "remove", "run"},
	"routes": {"set", "remove"},
}

// appSubcommands are the actions lpod answers in Go only with a
// subcommand, which comes before APP in the hidden command, such as "lpod
// demo ondemand status --json" as "lpod _app ondemand status demo --json".
// The action's other subcommands are the bash script's.
var appSubcommands = map[string]string{
	"ondemand": "status",
}

// listingNames are the listings an application may be named like, as in
// "lpod pods status --json" for Pods' own application, as the bash script
// has them.
var listingNames = []string{"containers", "images", "volumes", "networks", "journal", "events", "settings", "pods"}

// hostCommands are lpod's commands of one host resource, such as "lpod
// volume rm NAME --json". With --json, the bash script never reads them as
// an application, even the ones lpod doesn't answer in Go yet.
var hostCommands = []string{"container", "image", "volume", "network", "quadlet", "proxy"}

// asAppCommand returns args as the hidden application command when they're
// "APP ACTION ... --json" with an action lpod answers in Go, and APP isn't
// one of root's commands or hostCommands, or is a listing.
func asAppCommand(root *cobra.Command, args []string) ([]string, bool) {
	if len(args) < 2 || !slices.Contains(args, "--json") || slices.Contains(hostCommands, args[0]) {
		return args, false
	}

	subcommand, withSubcommand := appSubcommands[args[1]]

	switch subcommands, ok := appActions[args[1]]; {
	case withSubcommand && (len(args) < 3 || args[2] != subcommand):
		return args, false
	case !withSubcommand && (!ok || (len(args) > 2 && slices.Contains(subcommands, args[2]))):
		return args, false
	}

	if command, _, err := root.Find(args[:1]); err == nil && command != root && !slices.Contains(listingNames, args[0]) {
		return args, false
	}

	if withSubcommand {
		return append([]string{appCommand, args[1], args[2], args[0]}, args[3:]...), true
	}

	return append([]string{appCommand, args[1], args[0]}, args[2:]...), true
}

// sources are the clients the application commands read the host with.
func sources() applications.Sources {
	podmanClient, systemdClient := clients()

	return applications.Sources{
		Podman:  podmanClient,
		Systemd: systemdClient,
		Journal: journal.Reader{User: !rootful(), Run: runner.Exec},
		Dirs:    quadlet.SearchDirs(rootful()),
	}
}

// newApps returns "lpod apps [--json]".
func newApps() *cobra.Command {
	var asJSON bool

	command := &cobra.Command{
		Use:   "apps",
		Short: "List the installed applications, with their state",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			apps, err := applications.List(cmd.Context(), sources())
			if err != nil {
				return err
			}

			if asJSON {
				payload := contract.Apps{Contract: contract.Current, Applications: []contract.Application{}}
				for _, app := range apps {
					payload.Applications = append(payload.Applications, app.Application)
				}

				return contract.Write(cmd.OutOrStdout(), payload)
			}

			table := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(table, "APPLICATION\tSTATUS\tUNIT\tIMAGE")

			for _, app := range apps {
				image := ""
				if app.Image != nil {
					image = *app.Image
				}

				_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", app.Name, app.Status, app.Unit, image)
			}

			return table.Flush()
		},
	}

	command.Flags().BoolVar(&asJSON, "json", false, "print them as JSON")

	return command
}

// newApp returns the hidden "lpod _app ACTION APP", which runs
// "lpod APP ACTION".
func newApp() *cobra.Command {
	app := &cobra.Command{Use: appCommand + " ACTION APP", Hidden: true}

	status := &cobra.Command{
		Use:   "status APP --json",
		Short: "Show an application, with its volumes, secrets and containers",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			found, err := applications.Find(cmd.Context(), sources(), args[0])
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.AppStatus{Contract: contract.Current, Application: found.ApplicationDetail})
		},
	}

	status.Flags().Bool("json", false, "print it as JSON, which is the only way it prints it")
	app.AddCommand(status, newAppFiles(), newAppLogs(), newAppTimers(), newAppRoutes(), newAppOnDemand())

	return app
}

// resolve finds the application name for the commands that only need its
// Quadlets.
func resolve(cmd *cobra.Command, name string) (applications.Resolved, error) {
	podmanClient, _ := clients()

	return applications.Resolve(cmd.Context(), podmanClient, name)
}

// newAppFiles returns "lpod APP files --json".
func newAppFiles() *cobra.Command {
	command := &cobra.Command{
		Use:   "files APP --json",
		Short: "Show an application's Quadlets and their drop-ins",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			files, err := app.Files()
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.AppFiles{Contract: contract.Current, Files: files})
		},
	}

	command.Flags().Bool("json", false, "print them as JSON, which is the only way it prints them")

	return command
}

// newAppLogs returns "lpod APP logs --json".
func newAppLogs() *cobra.Command {
	options := journal.Options{Priority: -1}

	command := &cobra.Command{
		Use:   "logs APP --json",
		Short: "Show the journal of an application's containers, pods and kubes",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			payload, err := app.Logs(cmd.Context(), journal.Reader{User: !rootful(), Run: runner.Exec}, options)
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), payload)
		},
	}

	command.Flags().Bool("json", false, "print it as JSON, which is the only way it prints it")
	command.Flags().IntVar(&options.Lines, "lines", 100, "how many entries, the last ones, up to 99999")
	command.Flags().StringVar(&options.Since, "since", "", "from a time journalctl reads, such as 2026-11-18 or -1h, or boot")

	return command
}

// newAppTimers returns "lpod APP timers --json".
func newAppTimers() *cobra.Command {
	command := &cobra.Command{
		Use:   "timers APP --json",
		Short: "Show the timers that start an application's containers",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			_, systemdClient := clients()

			payload, err := timers.List(cmd.Context(), systemdClient, systemd.UnitDir(rootful(), os.Getenv), app.Name)
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), payload)
		},
	}

	command.Flags().Bool("json", false, "print them as JSON, which is the only way it prints them")

	return command
}

// newAppRoutes returns "lpod APP routes --json".
func newAppRoutes() *cobra.Command {
	command := &cobra.Command{
		Use:   "routes APP --json",
		Short: "Show the hostnames the Pods proxy sends to an application",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			payload, err := routes.List(routes.SitesDir(os.Getenv("HOME")), systemd.UnitDir(rootful(), os.Getenv), app.Name)
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), payload)
		},
	}

	command.Flags().Bool("json", false, "print them as JSON, which is the only way it prints them")

	return command
}

// newAppOnDemand returns "lpod APP ondemand status --json".
func newAppOnDemand() *cobra.Command {
	command := &cobra.Command{Use: "ondemand", Short: "Show whether an application starts on demand"}

	status := &cobra.Command{
		Use:   "status APP --json",
		Short: "Show an application's on-demand settings, and whether it listens and is awake",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			_, systemdClient := clients()

			payload, err := ondemand.Status(cmd.Context(), systemdClient, systemd.UnitDir(rootful(), os.Getenv), app.Name, app.Main)
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), payload)
		},
	}

	status.Flags().Bool("json", false, "print it as JSON, which is the only way it prints it")
	command.AddCommand(status)

	return command
}
