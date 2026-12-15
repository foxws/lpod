package containers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/podman"
)

// actTimeout is how long Act waits for systemctl or Podman. With a unit,
// systemd does the work after lpod returns.
const actTimeout = 2 * time.Minute

// Act starts, stops or restarts the container name, for "lpod container
// NAME start|stop|restart --json". A container Quadlet runs goes through its
// unit, so the unit and the container stay in step, without waiting for
// systemd. Podman acts on any other container.
func Act(ctx context.Context, sources Sources, name, action string) error {
	ctx, cancel := context.WithTimeout(ctx, actTimeout)
	defer cancel()

	container, err := find(ctx, sources.Podman, name)
	if err != nil {
		return err
	}

	if container.Quadlet != nil {
		return sources.Systemd.Act(ctx, action, false, container.Quadlet.UnitName)
	}

	return sources.Podman.Act(ctx, action, container.Summary.Name)
}

// ExecLimit is how much of the end of its stdout and of its stderr Exec
// keeps, which is what a tool such as Pods shows.
const ExecLimit = 64 * 1024

// ExecOptions are the flags of "lpod container NAME exec".
type ExecOptions struct {
	// Stdin passes lpod's stdin on to the command, such as a password,
	// so it doesn't show in the arguments.
	Stdin   bool
	User    string
	Workdir string
	// Quadlet names the container by its Quadlet file instead, such as
	// "hello-worker.container" (see findByQuadlet).
	Quadlet bool
}

// errExecUsage is the message for an exec without a command.
var errExecUsage = errors.New("Usage: lpod container NAME exec [--quadlet] [--stdin] [--user USER] [--workdir DIR] --json -- COMMAND [ARG...]") //nolint:staticcheck // printed as it is

// Exec runs command in the running container name, for "lpod container
// NAME exec --json -- COMMAND", or with options.Quadlet, in the container
// of the Quadlet file name. It succeeds when the command ran, whatever
// its exit code, with the end of its output, and fails with what Podman said
// when Podman itself failed, such as for an unknown user.
func Exec(ctx context.Context, client podman.Client, name string, command []string, options ExecOptions, stdin io.Reader) (contract.ContainerExec, error) {
	if len(command) == 0 {
		return contract.ContainerExec{}, errExecUsage
	}

	findCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	finder := find
	if options.Quadlet {
		finder = findByQuadlet
	}

	container, err := finder(findCtx, client, name)
	if err != nil {
		return contract.ContainerExec{}, err
	}

	if container.State != "running" {
		return contract.ContainerExec{}, fmt.Errorf("%s isn't running, so nothing can run in it.", name) //nolint:staticcheck // printed as it is
	}

	stdout, stderr := &tail{limit: ExecLimit}, &tail{limit: ExecLimit}
	exec := podman.Exec{Container: container.Summary.Name, Command: command, User: options.User, Workdir: options.Workdir, Interactive: options.Stdin}

	// The command runs as long as it takes, as it would in a terminal...
	code, err := client.Exec(ctx, exec, stdin, stdout, stderr)
	if err != nil {
		return contract.ContainerExec{}, err
	}

	if podman.IsExecError(code, stderr.String()) {
		return contract.ContainerExec{}, errors.New(strings.TrimSpace(stderr.String()))
	}

	return contract.ContainerExec{Contract: contract.Current, ExitCode: code, Stdout: stdout.String(), Stderr: stderr.String()}, nil
}

// tail keeps the last limit bytes written to it.
type tail struct {
	limit int
	data  []byte
}

// Write keeps p, and drops what comes before the last limit bytes.
func (t *tail) Write(p []byte) (int, error) {
	t.data = append(t.data, p...)

	if extra := len(t.data) - t.limit; extra > 0 {
		t.data = append(t.data[:0], t.data[extra:]...)
	}

	return len(p), nil
}

// String is what it kept.
func (t *tail) String() string {
	return string(t.data)
}
