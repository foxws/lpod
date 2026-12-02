package main

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/mounts"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/quadlet"
)

// newAppMount returns "lpod APP mount read|write|rename|remove ... --json",
// which reads and writes files in the folders one of an application's
// containers bind-mounts from the host, by their paths inside the
// container.
func newAppMount() *cobra.Command {
	command := &cobra.Command{
		Use:         "mount read|write|rename|remove",
		Short:       "Read and write files in the folders an application's container bind-mounts",
		Annotations: map[string]string{groupOnly: "true"},
		Args:        cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return errors.New("Usage: lpod APP mount read|write|rename|remove PATH... [--container NAME] --json") //nolint:staticcheck // printed as it is
		},
	}

	var container string

	var stdin bool

	read := &cobra.Command{
		Use:   "read PATH APP --json",
		Short: "Print a file in a folder the container bind-mounts",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			files, err := mountFiles(cmd, args[1], container)
			if err != nil {
				return err
			}

			file, err := files.Read(args[0])
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.AppMountRead{Contract: contract.Current, File: file})
		},
	}

	write := &cobra.Command{
		Use:   "write PATH APP --stdin --json",
		Short: "Write a file in a folder the container bind-mounts, from stdin",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 2 || !stdin {
				return errors.New("Usage: lpod APP mount write PATH --stdin [--container NAME] --json") //nolint:staticcheck // printed as it is
			}

			files, err := mountFiles(cmd, args[1], container)
			if err != nil {
				return err
			}

			file, err := files.Write(args[0], cmd.InOrStdin())
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.AppMountWrite{Contract: contract.Current, File: file})
		},
	}

	write.Flags().BoolVar(&stdin, "stdin", false, "read the file from stdin, which is the only way it's read")

	rename := &cobra.Command{
		Use:   "rename FROM TO APP --json",
		Short: "Move a file to another path in the same mount, replacing what's there",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 3 {
				return errors.New("Usage: lpod APP mount rename FROM TO [--container NAME] --json") //nolint:staticcheck // printed as it is
			}

			files, err := mountFiles(cmd, args[2], container)
			if err != nil {
				return err
			}

			if err := files.Rename(args[0], args[1]); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	remove := &cobra.Command{
		Use:   "remove PATH... APP --json",
		Short: "Remove files in the folders the container bind-mounts",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			files, err := mountFiles(cmd, args[len(args)-1], container)
			if err != nil {
				return err
			}

			removed, err := files.Remove(args[:len(args)-1])
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.AppMountRemove{Contract: contract.Current, Removed: removed})
		},
	}

	for _, sub := range []*cobra.Command{read, write, rename, remove} {
		sub.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
		sub.Flags().StringVar(&container, "container", "", "the container Quadlet, without .container, instead of the application's main one")
	}

	protect(remove, "files")
	command.AddCommand(read, write, rename, remove)

	return command
}

// mountFiles are the files the container Quadlet named container of the
// application app sees through its bind mounts, or its main container's,
// when container is empty.
func mountFiles(cmd *cobra.Command, app, container string) (mounts.Files, error) {
	resolved, err := resolve(cmd, app)
	if err != nil {
		return mounts.Files{}, err
	}

	var chosen *podman.Quadlet

	for i, candidate := range resolved.Quadlets {
		if candidate.Ext() != "container" {
			continue
		}

		if (container == "" && candidate.UnitName == resolved.Main) || (container != "" && candidate.Base() == container) {
			chosen = &resolved.Quadlets[i]

			break
		}
	}

	switch {
	case chosen == nil && container == "":
		return mounts.Files{}, fmt.Errorf("%s's main unit isn't a container: pass --container NAME.", resolved.Name) //nolint:staticcheck // printed as it is
	case chosen == nil:
		return mounts.Files{}, fmt.Errorf("%s isn't a container Quadlet of %s.", container, resolved.Name) //nolint:staticcheck // printed as it is
	}

	units := quadlet.Load([]podman.Quadlet{*chosen}, quadlet.SearchDirs(rootful()))

	return mounts.Files{Container: chosen.Base(), Binds: mounts.Binds(units[0], specifiers())}, nil
}

// specifiers are what %h, %t, %u and %U stand for in the services lpod
// runs: the user's, or root's as root. %t is where the user's systemd
// keeps it (/run/user/UID) when XDG_RUNTIME_DIR isn't set, as over some
// SSH sessions, and a value that's still missing leaves out the mounts
// that use it.
func specifiers() mounts.Specifiers {
	uid := os.Getuid()

	runtimeDir := os.Getenv("XDG_RUNTIME_DIR")
	if rootful() {
		runtimeDir = "/run"
	} else if runtimeDir == "" {
		runtimeDir = "/run/user/" + strconv.Itoa(uid)
	}

	name, home := os.Getenv("USER"), os.Getenv("HOME")
	if current, err := user.Current(); err == nil {
		name = current.Username

		if home == "" {
			home = current.HomeDir
		}
	}

	return mounts.Specifiers{Home: home, RuntimeDir: runtimeDir, User: name, UID: uid}
}
