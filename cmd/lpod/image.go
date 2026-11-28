package main

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/images"
)

// newImage returns "lpod image pull REF --json" and "lpod image rm ID
// --json". Like the bash script, they only answer with --json.
func newImage() *cobra.Command {
	image := &cobra.Command{
		Use:         "image",
		Short:       "Pull or remove an image",
		Annotations: map[string]string{jsonOnly: "true"},
		Args:        cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return errors.New("Usage: lpod image pull REF|rm ID --json") //nolint:staticcheck // printed as it is
		},
	}

	image.Flags().Bool("json", false, "print the result as JSON")

	pull := &cobra.Command{
		Use:         "pull REF --json",
		Short:       "Pull an image, such as docker.io/library/valkey:9",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{jsonOnly: "true", takesArgs: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			podmanClient, _ := clients()

			if err := images.Pull(cmd.Context(), podmanClient, args[0]); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	remove := &cobra.Command{
		Use:         "rm ID --json",
		Short:       "Remove an image by its ID, which Podman refuses while a container uses it",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{jsonOnly: "true", takesArgs: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			podmanClient, _ := clients()

			if err := images.Remove(cmd.Context(), podmanClient, args[0]); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	for _, command := range []*cobra.Command{pull, remove} {
		command.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	}

	image.AddCommand(pull, remove)

	return image
}
