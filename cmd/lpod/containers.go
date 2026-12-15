package main

import (
	"errors"
	"os"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/foxws/lpod/internal/containers"
	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/journal"
	"github.com/foxws/lpod/internal/quadlet"
	"github.com/foxws/lpod/internal/runner"
)

// containerCommand is the hidden command "lpod container NAME ACTION
// --json" runs as, such as "lpod _container inspect --json -- NAME".
const containerCommand = "_container"

// errContainerUsage is what "lpod container" says without one of
// containerActions and --json.
var errContainerUsage = errors.New("Usage: lpod container NAME inspect|logs|stats|start|stop|restart|exec ... --json") //nolint:staticcheck // printed as it is

// containerActions are the actions of "lpod container NAME ACTION --json",
// which lpod answers in Go.
var containerActions = []string{"inspect", "logs", "stats", "start", "stop", "restart", "exec"}

// asContainerCommand returns args as the hidden container command when
// they're "container NAME ACTION ... --json". NAME comes after "--", so a
// name that starts with "-" isn't read as a flag: last, or for exec, first
// of the command's words, as in "lpod _container exec --json -- NAME sh".
func asContainerCommand(args []string) ([]string, bool) {
	if len(args) < 3 || args[0] != "container" || !slices.Contains(containerActions, args[2]) {
		return args, false
	}

	rest := args[3:]
	dashes := slices.Index(rest, "--")

	// The words after exec's "--" are the command's, and --json is lpod's
	// before them...
	flags := rest
	if dashes >= 0 {
		flags = rest[:dashes]
	}

	if !slices.Contains(flags, "--json") {
		return args, false
	}

	translated := append([]string{containerCommand, args[2]}, flags...)

	switch {
	case args[2] == "exec" && dashes >= 0:
		translated = append(translated, "--", args[1])

		return append(translated, rest[dashes+1:]...), true
	case dashes >= 0:
		// Only exec takes a command...
		return args, false
	}

	return append(translated, "--", args[1]), true
}

// containerSources are the clients the container commands read the host
// with.
func containerSources() containers.Sources {
	podmanClient, systemdClient := clients()

	return containers.Sources{
		Podman:  podmanClient,
		Systemd: systemdClient,
		Journal: journal.Reader{User: !rootful(), Run: runner.Exec},
		Dirs:    quadlet.SearchDirs(rootful()),
		Root:    os.DirFS("/"),
	}
}

// newContainer returns the hidden "lpod _container ACTION -- NAME", which
// runs "lpod container NAME ACTION".
func newContainer() *cobra.Command {
	container := &cobra.Command{Use: containerCommand + " ACTION NAME", Hidden: true}

	inspect := &cobra.Command{
		Use:   "inspect NAME --json",
		Short: "Show a container, with its mounts, networks, secrets and environment",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			payload, err := containers.Inspect(cmd.Context(), containerSources(), args[0])
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), payload)
		},
	}

	inspect.Flags().Bool("json", false, "print it as JSON, which is the only way it prints it")

	var lines int

	logs := &cobra.Command{
		Use:   "logs NAME --json",
		Short: "Show what a container logged last",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			payload, err := containers.Logs(cmd.Context(), containerSources(), args[0], lines)
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), payload)
		},
	}

	logs.Flags().Bool("json", false, "print them as JSON, which is the only way it prints them")
	logs.Flags().IntVar(&lines, "lines", 200, "how many lines, the last ones, up to 99999")

	stats := &cobra.Command{
		Use:   "stats NAME --json",
		Short: "Sample what a running container uses, once",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			podmanClient, _ := clients()

			payload, err := containers.Stats(cmd.Context(), podmanClient, os.DirFS("/"), args[0], time.Now)
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), payload)
		},
	}

	stats.Flags().Bool("json", false, "print them as JSON, which is the only way it prints them")
	container.AddCommand(inspect, logs, stats, newContainerExec())

	for _, action := range []string{"start", "stop", "restart"} {
		container.AddCommand(newContainerAct(action))
	}

	return container
}

// newContainerAct returns "lpod container NAME start|stop|restart --json".
func newContainerAct(action string) *cobra.Command {
	command := &cobra.Command{
		Use:   action + " NAME --json",
		Short: "Run " + action + " on a container, through its unit when Quadlet runs it, without waiting",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := containers.Act(cmd.Context(), containerSources(), args[0], action); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	command.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")

	return command
}

// newContainerExec returns "lpod container NAME exec [--stdin] [--user
// USER] [--workdir DIR] --json -- COMMAND [ARG...]".
func newContainerExec() *cobra.Command {
	var options containers.ExecOptions

	command := &cobra.Command{
		Use:   "exec NAME COMMAND [ARG...] --json",
		Short: "Run a command in a running container, and show its exit code and output",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			podmanClient, _ := clients()

			payload, err := containers.Exec(cmd.Context(), podmanClient, args[0], args[1:], options, cmd.InOrStdin())
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), payload)
		},
	}

	command.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	command.Flags().BoolVar(&options.Quadlet, "quadlet", false, "NAME is a container Quadlet, such as NAME.container, whose container it runs in")
	command.Flags().BoolVar(&options.Stdin, "stdin", false, "pass lpod's input on to the command, such as a password")
	command.Flags().StringVar(&options.User, "user", "", "run it as this user")
	command.Flags().StringVar(&options.Workdir, "workdir", "", "run it in this directory")

	return command
}
