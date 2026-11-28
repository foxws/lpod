// Package runner runs the commands lpod asks the host with, such as podman
// and systemctl. Code takes a Func, so tests give it a fake instead.
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

// Func runs name with args and returns its stdout. An error carries what the
// command printed on stderr.
type Func func(ctx context.Context, name string, args ...string) ([]byte, error)

// Exec runs the command on the host. Its stdin is empty, so a command never
// waits for input that Pods, over SSH, can't give it.
func Exec(ctx context.Context, name string, args ...string) ([]byte, error) {
	var stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if err != nil {
		return out, failure(name, args, stderr.String(), err)
	}

	return out, nil
}

// Combined runs the command on the host like Exec, and returns what it
// printed on stdout and stderr together, in the order it printed them, as
// a terminal shows it. A container's logs are on both.
func Combined(ctx context.Context, name string, args ...string) ([]byte, error) {
	var out bytes.Buffer

	// With the same writer for both, os/exec copies them in one goroutine,
	// so the lines stay in order...
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = &out
	cmd.Stderr = &out

	if err := cmd.Run(); err != nil {
		return out.Bytes(), failure(name, args, out.String(), err)
	}

	return out.Bytes(), nil
}

// StreamFunc runs name with args, with stdin as its input (none when it's
// nil) and its output written to stdout and stderr as it comes. It returns
// the command's exit code, and an error only when the command couldn't run.
type StreamFunc func(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, name string, args ...string) (int, error)

// Stream runs the command on the host, for a command whose input and output
// are the user's, such as "podman exec".
func Stream(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, name string, args ...string) (int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr

	err := cmd.Run()

	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() >= 0 {
		return exit.ExitCode(), nil
	} else if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}

	return 0, nil
}

// failure describes a command that failed, with the last line it printed on
// stderr, which usually says why.
func failure(name string, args []string, stderr string, err error) error {
	// A command run through env, such as "env GIT_TERMINAL_PROMPT=0 git
	// clone", is named by the command env runs...
	if name == "env" {
		for len(args) > 1 && strings.Contains(args[0], "=") {
			args = args[1:]
		}

		name, args = args[0], args[1:]
	}

	command := name
	if len(args) > 0 {
		command += " " + args[0]
	}

	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	if last := lines[len(lines)-1]; last != "" {
		return fmt.Errorf("%s: %s", command, last)
	}

	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fmt.Errorf("%s exited with %d", command, exit.ExitCode())
	}

	return fmt.Errorf("%s: %w", command, err)
}
