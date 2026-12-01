// Command lpod runs Podman Quadlet applications on a host. Its commands
// are cobra commands.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/foxws/lpod/internal/doctor"
)

// version is set by the release build, with -ldflags "-X main.version=…".
var version = "dev"

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

// run runs args, and returns the exit code, which is 1 when the command
// failed.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	// "lpod container NAME ACTION --json" and "lpod APP ACTION --json" run
	// as hidden commands, and "lpod quadlet install APP" with APP last...
	if translated, ok := asContainerCommand(args); ok {
		args = translated
	} else if translated, ok := asQuadletInstall(args); ok {
		args = translated
	} else if translated, ok := asAppCommand(newRoot(io.Discard), args); ok {
		args = translated
	}

	// "lpod container NAME ACTION" with an action lpod lacks, or without
	// --json, would read as an unknown command...
	if len(args) > 0 && args[0] == "container" {
		_, _ = fmt.Fprintln(stderr, errContainerUsage)

		return 1
	}

	root := newRoot(stdout)

	root.SetArgs(args)

	if err := root.ExecuteContext(ctx); err != nil {
		// "lpod doctor" printed its problems already...
		if errors.Is(err, doctor.ErrProblems) {
			return 1
		}

		// A command lpod ran for the user said what went wrong...
		var code exitCode
		if errors.As(err, &code) {
			return int(code)
		}

		// An application's actions only run with --json...
		if strings.HasPrefix(err.Error(), "unknown command ") {
			err = fmt.Errorf("%w\nRun \"lpod help\" for lpod's commands, and add --json to an application's or a container's actions", err)
		}

		// Nothing can be done when stderr itself fails...
		_, _ = fmt.Fprintln(stderr, err)

		return 1
	}

	return 0
}
