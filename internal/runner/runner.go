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
	"time"
)

// waitDelay is how long a command's pipes may stay open after it exited or
// was killed, such as by a process it started that still holds them, as
// git's remote helpers and ssh can. Without it, a command killed on its
// timeout could still hang lpod, and the command Pods runs over SSH. Tests
// shorten it.
var waitDelay = 5 * time.Second

// command is name with args, killed when ctx ends, which never waits more
// than waitDelay for its pipes after that.
func command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = waitDelay

	return cmd
}

// Func runs name with args and returns its stdout. An error carries what the
// command printed on stderr.
type Func func(ctx context.Context, name string, args ...string) ([]byte, error)

// Exec runs the command on the host. Its stdin is empty, so a command never
// waits for input that Pods, over SSH, can't give it.
func Exec(ctx context.Context, name string, args ...string) ([]byte, error) {
	var stderr bytes.Buffer

	cmd := command(ctx, name, args...)
	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if err = exited(err); err != nil {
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
	cmd := command(ctx, name, args...)
	cmd.Stdout = &out
	cmd.Stderr = &out

	if err := exited(cmd.Run()); err != nil {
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
	cmd := command(ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr

	err := exited(cmd.Run())

	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() >= 0 {
		return exit.ExitCode(), nil
	} else if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}

	return 0, nil
}

// exited is err of a command that ran, without exec.ErrWaitDelay: the
// command exited with 0, and only a process it left behind held its output
// open past waitDelay, so what it printed is all there is.
func exited(err error) error {
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}

	return err
}

// Error is a command that failed. Its message says why, and Code is the
// exit code it exited with, or -1 when it didn't run or was killed.
type Error struct {
	message string
	Code    int
	err     error
}

func (e *Error) Error() string {
	return e.message
}

// Unwrap is the error os/exec returned.
func (e *Error) Unwrap() error {
	return e.err
}

// ExitCode is the code a command that returned err exited with: 0 when err
// is nil, or -1 when it didn't exit, such as when it couldn't run.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}

	var failed *Error
	if errors.As(err, &failed) {
		return failed.Code
	}

	return -1
}

// failure describes a command that failed, with the last line it printed on
// stderr, which usually says why, and the code it exited with.
func failure(name string, args []string, stderr string, err error) error {
	code := -1

	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	}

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
		return &Error{message: fmt.Sprintf("%s: %s", command, last), Code: code, err: err}
	}

	if code >= 0 {
		return &Error{message: fmt.Sprintf("%s exited with %d", command, code), Code: code, err: err}
	}

	return &Error{message: fmt.Sprintf("%s: %v", command, err), Code: code, err: err}
}
