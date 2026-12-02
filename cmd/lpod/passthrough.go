package main

import (
	"errors"
	"os/exec"
	"strconv"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/foxws/lpod/internal/runner"
)

// exitCode is the exit code of a command lpod ran for the user, such as
// podman for "lpod list", which lpod exits with too, without a message of
// its own: the command said what went wrong.
type exitCode int

// Error says what the code is, for a log.
func (e exitCode) Error() string {
	return "exited with " + strconv.Itoa(int(e))
}

// signalled says whether err is of a command a signal stopped, such as
// SIGPIPE, and which signal.
func signalled(err error) (int, bool) {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return 0, false
	}

	status, ok := exit.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return 0, false
	}

	return int(status.Signal()), true
}

// passThrough is a command of lpod that runs another one with the user's
// arguments, as they are.
type passThrough struct {
	name, short string
	// protect is the category of lpod.conf's "protect" that turns it off,
	// for a command that removes something.
	protect string
	// command is what runs, before the arguments, such as "podman quadlet
	// list". The first word is "podman" or "systemctl", which become the
	// podman and systemctl lpod runs.
	command []string
}

// passThroughs are lpod's commands that hand the rest of the line to podman
// quadlet or systemd.
var passThroughs = []passThrough{
	{"install", "Install Quadlet files, as podman quadlet install does", "", []string{"podman", "quadlet", "install"}},
	{"remove", "Remove Quadlets, as podman quadlet rm does", "apps", []string{"podman", "quadlet", "rm"}},
	{"uninstall", "Remove Quadlets with their whole application, as podman quadlet rm --recursive does", "apps", []string{"podman", "quadlet", "rm", "--recursive"}},
	{"list", "List the installed Quadlets, as podman quadlet list does", "", []string{"podman", "quadlet", "list"}},
	{"print", "Print a Quadlet, as podman quadlet print does", "", []string{"podman", "quadlet", "print"}},
	{"reload", "Reload systemd's units, as systemctl daemon-reload does", "", []string{"systemctl", "daemon-reload"}},
}

// newPassThroughs returns the pass-through commands. Their flags are the
// other command's, so lpod doesn't read them.
func newPassThroughs() []*cobra.Command {
	commands := make([]*cobra.Command, 0, len(passThroughs))

	for _, p := range passThroughs {
		passThrough := &cobra.Command{
			Use:                p.name + " [ARG...]",
			Short:              p.short,
			DisableFlagParsing: true,
			RunE: func(cmd *cobra.Command, args []string) error {
				podmanClient, systemdClient := clients()

				name, command := podmanClient.Binary, p.command[1:]
				if p.command[0] == "systemctl" {
					name, command = systemdClient.Systemctl[0], append(append([]string{}, systemdClient.Systemctl[1:]...), command...)
				}

				code, err := runner.Stream(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr(), name, append(command, args...)...)
				if signal, ok := signalled(err); ok {
					// As a shell says it, quietly: such as when the reader
					// of "lpod list | head" stops reading...
					return exitCode(128 + signal)
				} else if err != nil {
					return err
				}

				if code != 0 {
					return exitCode(code)
				}

				return nil
			},
		}

		if p.protect != "" {
			protect(passThrough, p.protect)
		}

		commands = append(commands, passThrough)
	}

	return commands
}
