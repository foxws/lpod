package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/foxws/lpod/internal/applications"
	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/suspend"
	"github.com/foxws/lpod/internal/systemd"
)

// errSuspendStdin is the message for "suspend enable" without --stdin.
var errSuspendStdin = errors.New(`Pass the settings on stdin, with --stdin, as {"containers": [...], "after": ..., "visits": ...}.`) //nolint:staticcheck // printed as it is

// suspendMachine runs suspend on the host lpod runs on.
func suspendMachine() suspend.Machine {
	podmanClient, systemdClient := clients()

	// The units run lpod by the path it runs from now...
	executable, _ := os.Executable()

	return suspend.Machine{
		Podman:     podmanClient,
		Systemd:    systemdClient,
		UnitDir:    systemd.UnitDir(rootful(), os.Getenv),
		StateDir:   suspend.StateDir(rootful(), os.Getenv("HOME")),
		Executable: executable,
		Now:        time.Now,
	}
}

// suspendApp is the application app as suspend sees it: its container
// Quadlets by their names without ".container", with their units, and the
// one of its main unit.
func suspendApp(app applications.Resolved) suspend.Application {
	seen := suspend.Application{Name: app.Name, Main: app.Main, Containers: map[string]string{}}

	for _, quadlet := range app.Quadlets {
		seen.Quadlets = append(seen.Quadlets, quadlet.Path)

		base, ok := strings.CutSuffix(quadlet.Name, ".container")
		if !ok {
			continue
		}

		seen.Containers[base] = quadlet.UnitName

		if quadlet.UnitName == app.Main {
			seen.MainContainer = base
		}
	}

	return seen
}

// newAppSuspend returns "lpod APP suspend enable --stdin|disable|status|
// containers --json", with the hidden "tick" its timer runs and "wake" its path unit
// runs. APP comes last.
func newAppSuspend() *cobra.Command {
	command := &cobra.Command{Use: "suspend", Short: "Pause an application's background containers while it's quiet"}

	var stdin bool

	enable := &cobra.Command{
		Use:   "enable APP --stdin --json",
		Short: "Pause the containers on stdin when the application is quiet, and start them on the next visit",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !stdin {
				return errSuspendStdin
			}

			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			if err := suspendMachine().Enable(cmd.Context(), suspendApp(app), cmd.InOrStdin()); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	enable.Flags().BoolVar(&stdin, "stdin", false, `read the settings from stdin, which is the only way they're read`)

	disable := &cobra.Command{
		Use:   "disable APP --json",
		Short: "Start what suspend paused, and turn it off",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			if err := suspendMachine().Disable(cmd.Context(), suspendApp(app)); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	status := &cobra.Command{
		Use:   "status APP --json",
		Short: "Show an application's suspend settings, what it paused, and why",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			payload, err := suspendMachine().Status(app.Name)
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), payload)
		},
	}

	containers := &cobra.Command{
		Use:   "containers APP --json",
		Short: "Show the containers suspend can pause, and what needs each",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			payload, err := suspendMachine().Containers(cmd.Context(), suspendApp(app))
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), payload)
		},
	}

	command.AddCommand(enable, disable, status, containers, newSuspendTick("tick", false), newSuspendTick("wake", true))

	for _, sub := range command.Commands() {
		sub.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	}

	return command
}

// newSuspendTick returns the hidden "lpod APP suspend tick --json", which
// decides what to do now and does it, or with visited, "wake --json", which
// decides as after a visit. Its units run it every minute, so it prints
// only a decision it acts on, a pause or a wake, as one line of JSON for
// the journal, starting with "<5>" so systemd logs it as a notice. A keep
// prints nothing: the state keeps it, for "suspend status".
func newSuspendTick(name string, visited bool) *cobra.Command {
	return &cobra.Command{
		Use:    name + " APP --json",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := resolve(cmd, args[0])
			if err != nil {
				return err
			}

			decision, err := suspendMachine().Tick(cmd.Context(), suspendApp(app), visited)
			if err != nil || decision.Action == suspend.Keep {
				return err
			}

			containers := decision.Containers
			if containers == nil {
				containers = []string{}
			}

			if _, err := io.WriteString(cmd.OutOrStdout(), "<5>"); err != nil {
				return err
			}

			encoder := json.NewEncoder(cmd.OutOrStdout())
			encoder.SetEscapeHTML(false)

			return encoder.Encode(struct {
				Contract int `json:"contract"`
				contract.SuspendDecision
			}{contract.Current, contract.SuspendDecision{Action: string(decision.Action), Containers: containers, Reason: decision.Reason, At: contract.Time{Time: decision.At}}})
		},
	}
}
