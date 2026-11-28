package main

import (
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

// containerActions are the actions of "lpod container NAME ACTION --json"
// lpod answers in Go. The others, which change the container, are still
// the bash script's.
var containerActions = []string{"inspect", "logs", "stats"}

// asContainerCommand returns args as the hidden container command when
// they're "container NAME ACTION ... --json" with an action lpod answers in
// Go. NAME goes last, after "--", so a name that starts with "-" isn't read
// as a flag.
func asContainerCommand(args []string) ([]string, bool) {
	if len(args) < 3 || args[0] != "container" || !slices.Contains(containerActions, args[2]) || !slices.Contains(args, "--json") || slices.Contains(args[3:], "--") {
		return args, false
	}

	translated := append([]string{containerCommand, args[2]}, args[3:]...)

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

			payload, err := containers.Stats(cmd.Context(), podmanClient, args[0], time.Now)
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), payload)
		},
	}

	stats.Flags().Bool("json", false, "print them as JSON, which is the only way it prints them")
	container.AddCommand(inspect, logs, stats)

	return container
}
