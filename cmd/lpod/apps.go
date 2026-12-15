package main

import (
	"errors"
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
	"github.com/foxws/lpod/internal/suspend"
	"github.com/foxws/lpod/internal/systemd"
	"github.com/foxws/lpod/internal/timers"
)

// appCommand is the hidden command the application commands run as, such
// as "lpod demo status --json" as "lpod _app status demo --json". No
// application is named "_app", since a name starts with a letter or digit.
const appCommand = "_app"

// appActions are the actions of "lpod APP ACTION --json", with the
// subcommands lpod no longer has, such as "lpod APP routes set" of lpod
// 4.3, which are unknown commands instead of arguments of the action.
var appActions = map[string][]string{
	"status":   nil,
	"files":    nil,
	"secret":   nil,
	"logs":     nil,
	"timers":   nil,
	"routes":   {"set"},
	"up":       nil,
	"down":     nil,
	"restart":  nil,
	"redeploy": nil,
	"remove":   nil,
	"reload":   nil,
	"suspend":  nil,
	"mount":    nil,
}

// appSubcommands are the actions lpod answers in Go only with one of their
// subcommands, which comes before APP in the hidden command, such as "lpod
// demo ondemand status --json" as "lpod _app ondemand status demo --json".
// The action's other subcommands, such as "ondemand enable" of lpod 4.3,
// are unknown commands.
var appSubcommands = map[string][]string{
	"ondemand": {"status", "disable"},
}

// subcommandsFirst are the actions whose subcommands go first in the hidden
// command, and APP last, after "--", so an application named like a
// subcommand, such as "run", is still the application: "lpod demo timers
// set --stdin --json" runs as "lpod _app timers set --stdin --json -- demo".
var subcommandsFirst = map[string][]string{
	"timers":  {"set", "remove", "run"},
	"routes":  {"remove"},
	"files":   {"write", "remove"},
	"secret":  {"add"},
	"suspend": {"enable", "disable", "status", "tick", "wake"},
	"mount":   {"read", "write", "rename", "remove"},
}

// listingNames are the listings an application may be named like, as in
// "lpod pods status --json" for Pods' own application.
var listingNames = []string{"containers", "images", "volumes", "networks", "journal", "events", "settings", "pods"}

// hostCommands are lpod's commands of one host resource, such as "lpod
// volume rm NAME --json", which are never read as an application.
var hostCommands = []string{"container", "image", "volume", "network", "quadlet", "proxy"}

// asAppCommand returns args as the hidden application command when they're
// "APP ACTION ... --json" with an action lpod answers in Go, and APP isn't
// one of root's commands or hostCommands, or is a listing.
func asAppCommand(root *cobra.Command, args []string) ([]string, bool) {
	if len(args) < 2 || !slices.Contains(args, "--json") || slices.Contains(hostCommands, args[0]) {
		return args, false
	}

	only, withSubcommand := appSubcommands[args[1]]

	switch subcommands, ok := appActions[args[1]]; {
	case withSubcommand && (len(args) < 3 || !slices.Contains(only, args[2])):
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

	if subcommands, ok := subcommandsFirst[args[1]]; ok {
		rest := args[2:]

		// The words after "--" stay the action's, before APP...
		if slices.Contains(rest, "--") {
			return args, false
		}

		translated := []string{appCommand, args[1]}
		if len(rest) > 0 && slices.Contains(subcommands, rest[0]) {
			translated, rest = append(translated, rest[0]), rest[1:]
		}

		translated = append(translated, rest...)

		return append(translated, "--", args[0]), true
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
	app.AddCommand(status, newAppFiles(), newAppLogs(), newAppTimers(), newAppRoutes(), newAppOnDemand(), newAppSecret(), newAppSuspend(), newAppMount())
	app.AddCommand(newAppStart("up"), newAppStart("restart"), newAppDown(), newAppRedeploy(), newAppRemove(), newAppReload())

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

			files, err := app.Files(quadlet.SearchDirs(rootful()))
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.AppFiles{Contract: contract.Current, Files: files})
		},
	}

	command.Flags().Bool("json", false, "print them as JSON, which is the only way it prints them")

	var stdin bool

	write := &cobra.Command{
		Use:   "write NAME APP --stdin --json",
		Short: "Write a drop-in next to one of an application's Quadlets, from stdin",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			written := args[:len(args)-1]

			switch {
			case len(written) == 0 || !stdin:
				return errors.New("Usage: lpod APP files write NAME --stdin --json") //nolint:staticcheck // printed as it is
			case len(written) > 1:
				return errors.New("Write one drop-in at a time.") //nolint:staticcheck // printed as it is
			}

			app, err := resolve(cmd, args[len(args)-1])
			if err != nil {
				return err
			}

			payload, err := editor().WriteDropin(cmd.Context(), app, written[0], cmd.InOrStdin())
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), payload)
		},
	}

	write.Flags().BoolVar(&stdin, "stdin", false, "read the drop-in from stdin, which is the only way it's read")

	remove := &cobra.Command{
		Use:   "remove NAME... APP --json",
		Short: "Remove some of an application's Quadlets and drop-ins",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[len(args)-1])
			if err != nil {
				return err
			}

			payload, err := editor().RemoveFiles(cmd.Context(), app, args[:len(args)-1])
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), payload)
		},
	}

	for _, sub := range []*cobra.Command{write, remove} {
		sub.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	}

	protect(remove, "files")
	command.AddCommand(write, remove)

	return command
}

// editor changes applications' files on the host lpod runs on.
func editor() applications.Editor {
	podmanClient, systemdClient := clients()

	return applications.Editor{Podman: podmanClient, Systemd: systemdClient}
}

// errSecretUsage is the message for "lpod APP secret" without add.
var errSecretUsage = errors.New("Usage: lpod APP secret add NAME --type env|mount --target TARGET --json") //nolint:staticcheck // printed as it is

// newAppSecret returns "lpod APP secret add NAME --type env|mount --target
// TARGET --json".
func newAppSecret() *cobra.Command {
	command := &cobra.Command{
		Use:         "secret APP --json",
		Short:       "Give an application's main container a secret",
		Annotations: map[string]string{groupOnly: "true"},
		RunE:        func(*cobra.Command, []string) error { return errSecretUsage },
	}

	command.Flags().Bool("json", false, "print the result as JSON")

	options := applications.SecretOptions{Type: "env"}

	add := &cobra.Command{
		Use:   "add NAME APP --json",
		Short: "Give an application's main container a secret, with a drop-in next to its Quadlet",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 2 {
				return errSecretUsage
			}

			app, err := resolve(cmd, args[1])
			if err != nil {
				return err
			}

			if err := editor().AddSecret(cmd.Context(), app, args[0], options); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	add.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	add.Flags().StringVar(&options.Type, "type", "env", "env for an environment variable, or mount for a file in /run/secrets")
	add.Flags().StringVar(&options.Target, "target", "", "the variable, or the file, which is the secret's name by default")
	command.AddCommand(add)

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

// newAppTimers returns "lpod APP timers --json", with "set --stdin",
// "remove" and "run NAME" under it. APP comes last.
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

	var stdin bool

	set := &cobra.Command{
		Use:   "set APP --stdin --json",
		Short: "Replace an application's timers with the ones on stdin",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := timers.RequireStdin(stdin); err != nil {
				return err
			}

			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			if err := timerMachine().Set(cmd.Context(), app.Name, app.Quadlets, cmd.InOrStdin()); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	set.Flags().BoolVar(&stdin, "stdin", false, `read the timers from stdin, as {"timers": [...]}, which is the only way they're read`)

	remove := &cobra.Command{
		Use:   "remove APP --json",
		Short: "Remove an application's timers",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			if err := timerMachine().Remove(cmd.Context(), app.Name, app.Quadlets); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	run := &cobra.Command{
		Use:   "run NAME APP --json",
		Short: "Start the container of one of an application's timers now, without waiting",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[len(args)-1])
			if err != nil {
				return err
			}

			name := ""
			if len(args) == 2 {
				name = args[0]
			}

			if err := timerMachine().Run(cmd.Context(), app.Name, name); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	for _, sub := range []*cobra.Command{set, remove, run} {
		sub.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	}

	command.AddCommand(set, remove, run)

	return command
}

// timerMachine changes the timers on the host lpod runs on.
func timerMachine() timers.Machine {
	_, systemdClient := clients()

	return timers.Machine{Systemd: systemdClient, Dir: systemd.UnitDir(rootful(), os.Getenv)}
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

	remove := &cobra.Command{
		Use:   "remove APP --json",
		Short: "Remove the routes lpod kept for an application, from before Pods kept them",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			reload, err := routes.Remove(routes.SitesDir(os.Getenv("HOME")), quadlet.Dir(rootful(), os.Getenv), app.Name)
			if err != nil {
				return err
			}

			if reload {
				_, systemdClient := clients()

				if err := systemdClient.DaemonReload(cmd.Context()); err != nil {
					return err
				}
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	remove.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	command.AddCommand(remove)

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

	disable := &cobra.Command{
		Use:   "disable APP --json",
		Short: "Take an application off on-demand, so it runs all the time again",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			_, systemdClient := clients()

			paths := make([]string, 0, len(app.Quadlets))
			for _, quadlet := range app.Quadlets {
				paths = append(paths, quadlet.Path)
			}

			removed, err := ondemand.Remove(cmd.Context(), systemdClient, systemd.UnitDir(rootful(), os.Getenv), app.Name, app.Main, paths)
			if err != nil {
				return err
			}

			if !removed {
				return fmt.Errorf("%s isn't on-demand.", app.Name) //nolint:staticcheck // printed as it is
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	disable.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	command.AddCommand(status, disable)

	return command
}

// actor runs the application actions on the host lpod runs on.
func actor() applications.Actor {
	podmanClient, systemdClient := clients()

	// Without its own path, only "redeploy --no-block" fails...
	executable, _ := os.Executable()

	return applications.Actor{
		Podman:     podmanClient,
		Systemd:    systemdClient,
		UnitDir:    systemd.UnitDir(rootful(), os.Getenv),
		SuspendDir: suspend.StateDir(rootful(), os.Getenv("HOME")),
		Executable: executable,
		Journal:    journal.Reader{User: !rootful(), Run: runner.Exec},
	}
}

// errForce is the message for --force without down.
var errForce = errors.New("--force only works with down.") //nolint:staticcheck // printed as it is

// newAppStart returns "lpod APP up|restart --json [--no-block]".
func newAppStart(action string) *cobra.Command {
	var noBlock, force bool

	short := "Start an application's main unit, or wake it when it's on demand"
	if action == "restart" {
		short = "Restart an application's main unit, or wake it when it's on demand and asleep"
	}

	command := &cobra.Command{
		Use:   action + " APP --json",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if force {
				return errForce
			}

			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			run := actor().Start
			if action == "restart" {
				run = actor().Restart
			}

			if err := run(cmd.Context(), app, !noBlock); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	command.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	command.Flags().BoolVar(&noBlock, "no-block", false, "return without waiting for systemd")
	command.Flags().BoolVar(&force, "force", false, "only for down")
	_ = command.Flags().MarkHidden("force")

	return command
}

// newAppDown returns "lpod APP down --json [--no-block] [--force]".
func newAppDown() *cobra.Command {
	var noBlock, force bool

	command := &cobra.Command{
		Use:   "down APP --json",
		Short: "Stop every service of an application",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			if force {
				err = actor().ForceStop(cmd.Context(), app)
			} else {
				err = actor().Stop(cmd.Context(), app, !noBlock)
			}

			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	command.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	command.Flags().BoolVar(&noBlock, "no-block", false, "return without waiting for systemd")
	command.Flags().BoolVar(&force, "force", false, "kill what doesn't stop, and clear the failed state, for an application that's stuck")

	return command
}

// newAppRedeploy returns "lpod APP redeploy --json [--no-block]".
func newAppRedeploy() *cobra.Command {
	var noBlock bool

	command := &cobra.Command{
		Use:   "redeploy APP --json",
		Short: "Pull an application's images and restart it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			if noBlock {
				err = actor().RedeployInBackground(cmd.Context(), app)
			} else {
				err = actor().Redeploy(cmd.Context(), app)
			}

			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	command.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	command.Flags().BoolVar(&noBlock, "no-block", false, "pull and restart in a transient unit, lpod-redeploy-APP, and return at once")

	return command
}

// newAppRemove returns "lpod APP remove [--volumes] [--images] [--secrets]
// --json".
func newAppRemove() *cobra.Command {
	var options applications.RemoveOptions

	command := &cobra.Command{
		Use:   "remove APP --json",
		Short: "Stop an application and remove its Quadlets, and with the flags, the data no other application uses",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			remover := applications.Remover{Editor: editor(), Timers: timerMachine(), Suspend: suspendMachine(), Dirs: quadlet.SearchDirs(rootful())}

			if err := remover.Remove(cmd.Context(), app, app.All, options); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	command.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	command.Flags().BoolVar(&options.Volumes, "volumes", false, "remove its volumes, with their data, that no other application uses")
	command.Flags().BoolVar(&options.Images, "images", false, "remove its images that no other application uses")
	command.Flags().BoolVar(&options.Secrets, "secrets", false, "remove its secrets that no other application uses")

	// "lpod APP remove --volumes" is refused when only volumes are
	// protected, as "lpod volume rm" is...
	for _, flag := range []string{"volumes", "images", "secrets"} {
		protectFlag(command, flag, flag)
	}

	protect(command, "apps")

	return command
}

// newAppReload returns "lpod APP reload --json [--no-block]".
func newAppReload() *cobra.Command {
	var noBlock bool

	command := &cobra.Command{
		Use:   "reload APP --json",
		Short: "Reload an application's main unit, as its Quadlet's ReloadCmd= or ReloadSignal= says",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			if err := actor().Reload(cmd.Context(), app, !noBlock); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	command.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	command.Flags().BoolVar(&noBlock, "no-block", false, "return without waiting for systemd")

	return command
}
