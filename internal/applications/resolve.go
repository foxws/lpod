package applications

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/journal"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/quadlet"
)

// Resolved is an application found from its Quadlets alone, for the
// commands that don't show its state, such as "lpod APP files". Unlike
// Find, it doesn't wait for "podman stats".
type Resolved struct {
	Name string
	// Quadlets are the application's Quadlets, in the order of "podman
	// quadlet list".
	Quadlets []podman.Quadlet
	// Services are the units of its containers, pods and kubes.
	Services []string
	// Main is its main unit, as "lpod apps" has it: its .pod, else its
	// .kube, else its .container, with the shortest name.
	Main string
	// All are every installed Quadlet, the other applications' too.
	All []podman.Quadlet
}

// Resolve finds the application name, which is an application or one of
// its Quadlets without the extension, as Find takes it.
func Resolve(ctx context.Context, client podman.Client, name string) (Resolved, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	quadlets, err := client.Quadlets(ctx)
	if err != nil {
		return Resolved{}, err
	}

	return resolve(quadlets, name)
}

// resolve is Resolve for the installed quadlets.
func resolve(quadlets []podman.Quadlet, name string) (Resolved, error) {
	found := Resolved{All: quadlets}

	for _, quadlet := range quadlets {
		if quadlet.Application() == name || quadlet.Base() == name {
			found.Name = quadlet.Application()

			break
		}
	}

	if found.Name == "" {
		return Resolved{}, fmt.Errorf("No application or Quadlet named %s is installed.", name) //nolint:staticcheck // printed as it is
	}

	for _, quadlet := range quadlets {
		if quadlet.Application() == found.Name {
			found.Quadlets = append(found.Quadlets, quadlet)
		}
	}

	// The services go by type, as Find has them...
	for _, ext := range []string{"container", "pod", "kube"} {
		for _, quadlet := range found.Quadlets {
			if quadlet.Ext() == ext {
				found.Services = append(found.Services, quadlet.UnitName)
			}
		}
	}

	// The main unit, as build chooses it...
	for _, ext := range []string{"pod", "kube", "container"} {
		var main *podman.Quadlet

		for i, quadlet := range found.Quadlets {
			if quadlet.Ext() == ext && (main == nil || len(quadlet.Name) < len(main.Name)) {
				main = &found.Quadlets[i]
			}
		}

		if main != nil {
			found.Main = main.UnitName

			break
		}
	}

	if len(found.Services) == 0 {
		return Resolved{}, fmt.Errorf("%s has no container, pod or kube Quadlet.", found.Name) //nolint:staticcheck // printed as it is
	}

	return found, nil
}

// Files are the application's Quadlets, each followed by its drop-ins from
// the "NAME.d" directory next to it, which "lpod APP files write" writes,
// for "lpod APP files --json". The drop-ins Quadlet reads from elsewhere,
// such as a "container.d" every container shares, aren't the
// application's own, so they're left out. Each Quadlet has the unit it
// generates and its effective directives, which those drop-ins can change
// too, so it's read with every drop-in from dirs (see quadlet.SearchDirs).
func (r Resolved) Files(dirs []string) ([]contract.AppFile, error) {
	files := []contract.AppFile{}

	for _, unit := range quadlet.Load(r.Quadlets, dirs) {
		installed := unit.Quadlet

		content, err := os.ReadFile(installed.Path)
		if err != nil {
			return nil, err
		}

		var service *string
		if name := unit.Service(); name != "" {
			service = &name
		}

		var effective map[string]map[string][]string
		if unit.Err == nil {
			effective = quadlet.Effective(unit.File)
		}

		files = append(files, contract.AppFile{Name: installed.Name, Path: installed.Path, Content: string(content), Unit: service, Effective: effective})

		dir := filepath.Join(filepath.Dir(installed.Path), installed.Name+".d")

		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}

		// ReadDir sorts by name, as the shell sorts a glob...
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			if !strings.HasSuffix(entry.Name(), ".conf") || !isFile(path) {
				continue
			}

			content, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}

			files = append(files, contract.AppFile{Name: installed.Name + ".d/" + entry.Name(), Path: path, Content: string(content)})
		}
	}

	return files, nil
}

// isFile says whether path is a regular file, after following a symlink.
func isFile(path string) bool {
	info, err := os.Stat(path)

	return err == nil && info.Mode().IsRegular()
}

// Logs reads the journal of the application's services, for "lpod APP
// logs --json".
func (r Resolved) Logs(ctx context.Context, reader journal.Reader, options journal.Options) (contract.Journal, error) {
	args, err := options.Args()
	if err != nil {
		return contract.Journal{}, err
	}

	units := make([]string, 0, len(r.Services))
	for _, service := range r.Services {
		units = append(units, "--unit="+service)
	}

	entries, err := reader.Read(ctx, append(units, args...)...)
	if err != nil {
		return contract.Journal{}, err
	}

	return contract.Journal{Contract: contract.Current, Entries: entries}, nil
}
