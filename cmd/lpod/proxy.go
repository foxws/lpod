package main

import (
	"context"
	"os"

	"github.com/spf13/cobra"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/proxy"
	"github.com/foxws/lpod/internal/quadlet"
	"github.com/foxws/lpod/internal/systemd"
)

// newProxy returns "lpod proxy routes --json" and "lpod proxy settings
// --json", which read what lpod 4.x kept for the Pods proxy, for Pods 2.0
// to import.
func newProxy() *cobra.Command {
	command := &cobra.Command{Use: "proxy", Short: "Show what lpod kept for the Pods proxy"}

	for _, read := range []struct {
		use, short string
		run        func(context.Context, proxy.Host) (any, error)
	}{
		{"routes --json", "Show whether the Pods proxy runs, and every application's routes", func(ctx context.Context, host proxy.Host) (any, error) {
			return proxy.Routes(ctx, host)
		}},
		{"settings --json", "Show how the Pods proxy gets its certificates, its ports and its image", func(ctx context.Context, host proxy.Host) (any, error) {
			return proxy.Settings(ctx, host)
		}},
	} {
		subcommand := &cobra.Command{
			Use:         read.use,
			Short:       read.short,
			Args:        cobra.NoArgs,
			Annotations: map[string]string{jsonOnly: "true"},
			RunE: func(cmd *cobra.Command, _ []string) error {
				payload, err := read.run(cmd.Context(), proxyHost())
				if err != nil {
					return err
				}

				return contract.Write(cmd.OutOrStdout(), payload)
			},
		}

		subcommand.Flags().Bool("json", false, "print it as JSON, which is the only way it prints it")
		command.AddCommand(subcommand)
	}

	return command
}

// proxyHost is the host lpod runs on, for the proxy's reads.
func proxyHost() proxy.Host {
	podmanClient, systemdClient := clients()

	return proxy.Host{
		Podman:     podmanClient,
		Systemd:    systemdClient,
		Home:       os.Getenv("HOME"),
		UnitDir:    systemd.UnitDir(rootful(), os.Getenv),
		SearchDirs: quadlet.SearchDirs(rootful()),
		Rootful:    rootful(),
		ReadFile:   os.ReadFile,
	}
}
