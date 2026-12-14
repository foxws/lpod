package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/foxws/lpod/internal/autoupdate"
	"github.com/foxws/lpod/internal/containers"
	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/images"
	"github.com/foxws/lpod/internal/networks"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/pods"
	"github.com/foxws/lpod/internal/prune"
	"github.com/foxws/lpod/internal/quadlet"
	"github.com/foxws/lpod/internal/secrets"
	"github.com/foxws/lpod/internal/volumes"
)

// newListing returns a "lpod NAME --json" command that prints what list
// reads from Podman. Like the bash script, it only answers with --json.
func newListing(name, short string, list func(context.Context, podman.Client) (any, error)) *cobra.Command {
	command := &cobra.Command{
		Use:   name + " --json",
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			podmanClient, _ := clients()

			payload, err := list(cmd.Context(), podmanClient)
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), payload)
		},
	}

	command.Flags().Bool("json", false, "print them as JSON, which is the only way it prints them")

	return command
}

// newListings returns the listings lpod answers in Go.
func newListings() []*cobra.Command {
	volumesListing := newListing("volumes", "List the volumes, and the folders containers mount", func(ctx context.Context, client podman.Client) (any, error) {
		return volumes.List(ctx, client, quadlet.SearchDirs(rootful()))
	})

	// "lpod volumes sizes --json" walks every file of every volume, so it's
	// a command of its own rather than part of the listing...
	volumesListing.AddCommand(newListing("sizes", "Measure the disk space of each volume", func(ctx context.Context, client podman.Client) (any, error) {
		return volumes.Sizes(ctx, client, rootful())
	}))

	volumesListing.AddCommand(protect(newListing("prune", "Remove every volume no container uses, with its data", func(ctx context.Context, client podman.Client) (any, error) {
		return prune.Volumes(ctx, client)
	}), "volumes"))

	imagesListing := newListing("images", "List the images, what uses them, and their updates", func(ctx context.Context, client podman.Client) (any, error) {
		return images.List(ctx, client, autoupdate.CacheFile(os.Getenv))
	})

	imagesListing.AddCommand(protect(newListing("prune", "Remove every image no container uses", func(ctx context.Context, client podman.Client) (any, error) {
		return prune.Images(ctx, client)
	}), "images"))

	var containerUnits bool

	containersListing := newListing("containers", "List the containers, with their applications and use", func(ctx context.Context, client podman.Client) (any, error) {
		return containers.List(ctx, client, os.DirFS("/"), unitSources(containerUnits))
	})

	containersListing.Flags().BoolVar(&containerUnits, "units", false, "add the .container Quadlets that have no container, such as a stopped application's, with the state of their units")

	containersListing.AddCommand(protect(newListing("prune", "Remove every stopped container", func(ctx context.Context, client podman.Client) (any, error) {
		return prune.Containers(ctx, client)
	}), "containers"))

	networksListing := newListing("networks", "List the networks, with what uses them", func(ctx context.Context, client podman.Client) (any, error) {
		return networks.List(ctx, client, quadlet.SearchDirs(rootful()))
	})

	networksListing.AddCommand(protect(newListing("prune", "Remove every network no container uses", func(ctx context.Context, client podman.Client) (any, error) {
		return prune.Networks(ctx, client)
	}), "networks"))

	var podUnits bool

	podsListing := newListing("pods", "List the pods, with their applications and containers", func(ctx context.Context, client podman.Client) (any, error) {
		return pods.List(ctx, client, unitSources(podUnits))
	})

	podsListing.Flags().BoolVar(&podUnits, "units", false, "add the .pod Quadlets that have no pod, such as a stopped application's, with the state of their units")

	return []*cobra.Command{
		volumesListing,
		imagesListing,
		containersListing,
		podsListing,
		networksListing,
		newSecrets(),
	}
}

// unitSources are what "--units" reads the Quadlets' units with, or nil
// without it.
func unitSources(on bool) *containers.Units {
	if !on {
		return nil
	}

	_, systemdClient := clients()

	return &containers.Units{Systemd: systemdClient, Dirs: quadlet.SearchDirs(rootful())}
}

// newSecrets returns "lpod secrets [--json]": the secrets, without their
// values, with what uses them and what's missing, as JSON or a table.
func newSecrets() *cobra.Command {
	var asJSON bool

	command := &cobra.Command{
		Use:   "secrets",
		Short: "List the secrets, without their values, with what uses them and what's missing",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			podmanClient, _ := clients()

			payload, err := secrets.List(cmd.Context(), podmanClient, quadlet.SearchDirs(rootful()))
			if err != nil {
				return err
			}

			if asJSON {
				return contract.Write(cmd.OutOrStdout(), payload)
			}

			table := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(table, "SECRET\tDRIVER\tUSED BY")

			for _, secret := range payload.Secrets {
				_, _ = fmt.Fprintf(table, "%s\t%s\t%s\n", secret.Name, secret.Driver, strings.Join(secret.UsedBy, ", "))
			}

			for _, missing := range payload.Missing {
				_, _ = fmt.Fprintf(table, "%s\t(missing)\t%s\n", missing.Name, strings.Join(missing.UsedBy, ", "))
			}

			return table.Flush()
		},
	}

	command.Flags().BoolVar(&asJSON, "json", false, "print them as JSON")

	return command
}
