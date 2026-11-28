package applications

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/foxws/lpod/internal/atomicfile"
	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/names"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/systemd"
)

// editTimeout is how long the file commands wait for Podman and systemd.
const editTimeout = 2 * time.Minute

// MaxDropin is the size of a drop-in "lpod APP files write" writes, at
// most.
const MaxDropin = 256 * 1024

// dropinPattern is the file name of a drop-in, which Quadlet reads.
var dropinPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*\.conf$`)

// Editor changes an application's files.
type Editor struct {
	Podman  podman.Client
	Systemd systemd.Client
}

// notAFile is the message for a name that isn't one of the application's
// files.
func notAFile(name, app string) error {
	return fmt.Errorf("%s isn't a file of %s.", name, app) //nolint:staticcheck // printed as it is
}

// DropinPath is where the drop-in name, as "lpod APP files" names it
// ("QUADLET.d/FILE.conf"), of the application r goes: in the drop-in
// directory next to its Quadlet. Any other name is refused, as are lpod's
// own drop-ins (lpod-*.conf), which only lpod's commands change, and a
// directory or file that's a symlink, so nothing outside that directory is
// touched.
func (r Resolved) DropinPath(name string) (string, error) {
	quadletName, file, ok := strings.Cut(name, ".d/")
	if !ok || !dropinPattern.MatchString(file) {
		return "", notAFile(name, r.Name)
	}

	if strings.HasPrefix(file, "lpod-") {
		return "", fmt.Errorf("%s was written by lpod, so lpod's own command changes it.", name) //nolint:staticcheck // printed as it is
	}

	quadlet, found := r.quadlet(quadletName)
	if !found {
		return "", notAFile(name, r.Name)
	}

	dir := filepath.Join(filepath.Dir(quadlet.Path), quadletName+".d")

	for _, path := range []string{dir, filepath.Join(dir, file)} {
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%s is a symlink, which lpod leaves alone.", name) //nolint:staticcheck // printed as it is
		}
	}

	return filepath.Join(dir, file), nil
}

// quadlet is the application's Quadlet named name, such as
// "demo-app.container".
func (r Resolved) quadlet(name string) (podman.Quadlet, bool) {
	for _, quadlet := range r.Quadlets {
		if quadlet.Name == name {
			return quadlet, true
		}
	}

	return podman.Quadlet{}, false
}

// errDropinSize is the message for a drop-in that's too large.
var errDropinSize = fmt.Errorf("A drop-in can be %d KiB at most.", MaxDropin/1024) //nolint:staticcheck // printed as it is

// WriteDropin writes the drop-in name of the application app with the
// content on r, for "lpod APP files write NAME --stdin --json", and
// reloads systemd. A running unit picks it up when it restarts. A drop-in
// that's there already is replaced.
func (e Editor) WriteDropin(ctx context.Context, app Resolved, name string, r io.Reader) (contract.AppFileWrite, error) {
	path, err := app.DropinPath(name)
	if err != nil {
		return contract.AppFileWrite{}, err
	}

	// It's read whole first, so a drop-in that's too large changes
	// nothing...
	content, err := io.ReadAll(io.LimitReader(r, MaxDropin+1))
	if err != nil {
		return contract.AppFileWrite{}, err
	}

	if len(content) > MaxDropin {
		return contract.AppFileWrite{}, errDropinSize
	}

	// Through a file that isn't a .conf, so the generator never reads it
	// half-written...
	if err := writeHidden(path, content); err != nil {
		return contract.AppFileWrite{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, editTimeout)
	defer cancel()

	if err := e.Systemd.DaemonReload(ctx); err != nil {
		return contract.AppFileWrite{}, err
	}

	return contract.AppFileWrite{Contract: contract.Current, File: contract.AppFile{Name: name, Path: path, Content: string(content)}}, nil
}

// writeHidden writes content to path through a hidden file next to it,
// ".lpod-write.*", which replaces it.
func writeHidden(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	temporary, err := os.CreateTemp(filepath.Dir(path), ".lpod-write.*")
	if err != nil {
		return err
	}

	defer func() { _ = os.Remove(temporary.Name()) }()

	if _, err := temporary.Write(content); err != nil {
		_ = temporary.Close()

		return err
	}

	if err := temporary.Close(); err != nil {
		return err
	}

	if err := os.Chmod(temporary.Name(), 0o644); err != nil {
		return err
	}

	return os.Rename(temporary.Name(), path)
}

// errNothingToRemove is the message for "files remove" without names.
var errNothingToRemove = errors.New("Usage: lpod APP files remove NAME... --json") //nolint:staticcheck // printed as it is

// RemoveFiles removes some of the application's files, named as "lpod APP
// files" names them, for "lpod APP files remove NAME... --json": a
// Quadlet, whose unit stops, or a drop-in next to one. Every name must be
// one of the application's files, or nothing is removed, and lpod's own
// drop-ins are refused. systemd reloads once afterwards.
//
// A Quadlet of an application installed with "podman quadlet install
// --application" stops and goes on its own, as Podman removes each of an
// application's Quadlets, since "podman quadlet rm" would refuse it, or with
// --recursive, remove the whole application. One installed on its own goes
// through "podman quadlet rm --force", which also stops a template's
// instances.
func (e Editor) RemoveFiles(ctx context.Context, app Resolved, removed []string) (contract.AppFilesRemove, error) {
	if len(removed) == 0 {
		return contract.AppFilesRemove{}, errNothingToRemove
	}

	var dropins []string
	var members, standalone []podman.Quadlet

	for _, name := range removed {
		if strings.Contains(name, "/") {
			path, err := app.DropinPath(name)
			if err != nil {
				return contract.AppFilesRemove{}, err
			}

			if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
				return contract.AppFilesRemove{}, notAFile(name, app.Name)
			}

			dropins = append(dropins, path)

			continue
		}

		quadlet, found := app.quadlet(name)
		if !found || names.Valid(name) != nil {
			return contract.AppFilesRemove{}, notAFile(name, app.Name)
		}

		if quadlet.App != "" {
			members = append(members, quadlet)
		} else {
			standalone = append(standalone, quadlet)
		}
	}

	ctx, cancel := context.WithTimeout(ctx, editTimeout)
	defer cancel()

	for _, path := range dropins {
		if err := os.Remove(path); err != nil {
			return contract.AppFilesRemove{}, err
		}
	}

	if len(members) > 0 {
		var units []string
		for _, quadlet := range members {
			if quadlet.UnitName != "" {
				units = append(units, quadlet.UnitName)
			}
		}

		if len(units) > 0 {
			if err := e.Systemd.Act(ctx, "stop", true, units...); err != nil {
				return contract.AppFilesRemove{}, err
			}
		}

		for _, quadlet := range members {
			if err := os.Remove(quadlet.Path); err != nil {
				return contract.AppFilesRemove{}, err
			}
		}
	}

	if len(standalone) > 0 {
		args := []string{"quadlet", "rm", "--force", "--"}
		for _, quadlet := range standalone {
			args = append(args, quadlet.Name)
		}

		if _, err := e.Podman.Run(ctx, e.Podman.Binary, args...); err != nil {
			return contract.AppFilesRemove{}, err
		}
	}

	if err := e.Systemd.DaemonReload(ctx); err != nil {
		return contract.AppFilesRemove{}, err
	}

	return contract.AppFilesRemove{Contract: contract.Current, Removed: removed}, nil
}

// SecretOptions are the flags of "lpod APP secret add".
type SecretOptions struct {
	// Type is "env" or "mount".
	Type string
	// Target is the variable for env, and the file under /run/secrets
	// for mount, which is the secret's name by default.
	Target string
}

var (
	// envPattern is an environment variable's name.
	envPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// mountPattern is a secret's file in the container.
	mountPattern = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)
)

// AddSecret gives the application's main container the secret name, for
// "lpod APP secret add NAME --type env|mount --target TARGET --json": it
// writes the drop-in lpod-secret-NAME.conf next to the container's
// Quadlet, and reloads systemd.
func (e Editor) AddSecret(ctx context.Context, app Resolved, name string, options SecretOptions) error {
	if !names.ValidSecret(name) {
		return fmt.Errorf("Invalid secret name: %s.", name) //nolint:staticcheck // printed as it is
	}

	switch options.Type {
	case "env":
		if !envPattern.MatchString(options.Target) {
			return errors.New("An env secret needs --target with an environment variable name.") //nolint:staticcheck // printed as it is
		}
	case "mount":
		if options.Target == "" {
			options.Target = name
		}

		if !mountPattern.MatchString(options.Target) || strings.Contains(options.Target, "..") {
			return fmt.Errorf("Invalid mount target: %s.", options.Target) //nolint:staticcheck // printed as it is
		}
	default:
		return fmt.Errorf("Unknown type: %s. Use env or mount.", options.Type) //nolint:staticcheck // printed as it is
	}

	// The main container is the one with the shortest name...
	var main podman.Quadlet

	for _, quadlet := range app.Quadlets {
		if quadlet.Ext() == "container" && (main.Name == "" || len(quadlet.Name) < len(main.Name)) {
			main = quadlet
		}
	}

	if main.Name == "" {
		return fmt.Errorf("%s has no container Quadlet to add the secret to.", app.Name) //nolint:staticcheck // printed as it is
	}

	path := filepath.Join(filepath.Dir(main.Path), main.Name+".d", "lpod-secret-"+name+".conf")
	content := "[Container]\nSecret=" + name + ",type=" + options.Type + ",target=" + options.Target + "\n"

	if err := atomicfile.Write(path, content); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, editTimeout)
	defer cancel()

	return e.Systemd.DaemonReload(ctx)
}
