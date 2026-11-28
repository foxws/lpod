package main

import (
	"os"
	"slices"

	"github.com/spf13/cobra"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/quadlet"
)

// newQuadlet returns "lpod quadlet check --stdin --json" and "lpod quadlet
// install APP --stdin --json". "lpod quadlet fetch|catalog|tags|head" are
// still the bash script's.
func newQuadlet() *cobra.Command {
	check := &cobra.Command{
		Use:         "check --stdin --json",
		Short:       "Check Quadlet files with the generator, next to the installed ones",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{jsonOnly: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			files, err := quadlet.ReadFiles(cmd.InOrStdin())
			if err != nil {
				return err
			}

			generator, err := quadlet.Generator(os.Getenv)
			if err != nil {
				return err
			}

			podmanClient, _ := clients()
			checker := quadlet.Checker{Generator: generator, Installed: quadlet.Dir(rootful(), os.Getenv), User: !rootful(), Stream: podmanClient.Stream}

			result, err := checker.Check(cmd.Context(), files)
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), result)
		},
	}

	check.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	check.Flags().Bool("stdin", false, `read the files from stdin, as {"files": [{"name", "content"}]}, which is the only way they're read`)

	var options quadlet.InstallOptions
	var stdin bool

	install := &cobra.Command{
		Use:         "install APP --stdin --json",
		Short:       "Install Quadlet files from stdin as an application",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{jsonOnly: "true", takesArgs: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := quadlet.ValidApplication(args[0]); err != nil {
				return err
			}

			if err := quadlet.RequireStdin(stdin); err != nil {
				return err
			}

			files, err := quadlet.ReadFiles(cmd.InOrStdin())
			if err != nil {
				return err
			}

			podmanClient, systemdClient := clients()
			installer := quadlet.Installer{Podman: podmanClient, Systemd: systemdClient}

			if err := installer.Install(cmd.Context(), args[0], files, options); err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), contract.Done())
		},
	}

	install.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")
	install.Flags().BoolVar(&stdin, "stdin", false, `read the files from stdin, as {"files": [{"name", "content"}]}, which is the only way they're read`)
	install.Flags().BoolVar(&options.Replace, "replace", false, "replace the application's files when it's installed")
	install.Flags().BoolVar(&options.Start, "start", false, "start its units afterwards, without waiting for them")

	return newGroup("quadlet", "Check and install Quadlet files", "Usage: lpod quadlet check|install|fetch|catalog|tags|head ... --json", check, install)
}

// asQuadletInstall returns "quadlet install APP ..." with APP after "--",
// as the bash script takes the word after install as the application's
// name, even one such as "-rf", which it refuses as a name.
func asQuadletInstall(args []string) ([]string, bool) {
	if len(args) < 3 || args[0] != "quadlet" || args[1] != "install" || slices.Contains(args[3:], "--") {
		return args, false
	}

	translated := append([]string{"quadlet", "install"}, args[3:]...)

	return append(translated, "--", args[2]), true
}
