package main

import (
	"os"
	"slices"

	"github.com/spf13/cobra"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/quadlet"
	"github.com/foxws/lpod/internal/repository"
	"github.com/foxws/lpod/internal/runner"
)

// newQuadlet returns "lpod quadlet
// check|install|fetch|catalog|tags|head|changes ... --json".
func newQuadlet() *cobra.Command {
	check := &cobra.Command{
		Use:   "check --stdin --json",
		Short: "Check Quadlet files with the generator, next to the installed ones",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			files, err := quadlet.ReadFilesWithDropins(cmd.InOrStdin())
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
		Use:   "install APP --stdin --json",
		Short: "Install Quadlet files from stdin as an application",
		Args:  cobra.ExactArgs(1),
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

	return newGroup("quadlet", "Check, install and fetch Quadlet files", "Usage: lpod quadlet check|install|fetch|catalog|tags|head|changes ... --json",
		check, install, newQuadletFetch(), newQuadletCatalog(), newQuadletHead(), newQuadletChanges(), newQuadletTags())
}

// gitClient runs git on the host.
func gitClient() repository.Client {
	return repository.Client{Run: runner.Exec}
}

// newRepositoryCommand returns a "lpod quadlet NAME URL --json" command,
// which prints what read returns for the URL.
func newRepositoryCommand(use, short string, read func(cmd *cobra.Command, url string) (any, error)) *cobra.Command {
	command := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			payload, err := read(cmd, args[0])
			if err != nil {
				return err
			}

			return contract.Write(cmd.OutOrStdout(), payload)
		},
	}

	command.Flags().Bool("json", false, "print the result as JSON, which is the only way it prints it")

	return command
}

// newQuadletFetch returns "lpod quadlet fetch URL --ref REF [--path DIR]
// --json".
func newQuadletFetch() *cobra.Command {
	var ref, path string

	command := newRepositoryCommand("fetch URL --ref REF --json", "Print the files of a directory of a Git repository, and its nearest pods.yml",
		func(cmd *cobra.Command, url string) (any, error) {
			return gitClient().Fetch(cmd.Context(), url, ref, path)
		})

	command.Flags().StringVar(&ref, "ref", "", "the branch or tag")
	command.Flags().StringVar(&path, "path", "", "the directory, the repository's root by default")

	return command
}

// newQuadletCatalog returns "lpod quadlet catalog URL --ref REF --json".
func newQuadletCatalog() *cobra.Command {
	var ref string

	command := newRepositoryCommand("catalog URL --ref REF --json", "Print the pods.yml of every directory at the root of a Git repository",
		func(cmd *cobra.Command, url string) (any, error) {
			return gitClient().Catalog(cmd.Context(), url, ref)
		})

	command.Flags().StringVar(&ref, "ref", "", "the branch or tag")

	return command
}

// newQuadletHead returns "lpod quadlet head URL --ref BRANCH --json".
func newQuadletHead() *cobra.Command {
	var ref string

	command := newRepositoryCommand("head URL --ref BRANCH --json", "Print the newest commit of a branch of a Git repository, without cloning it",
		func(cmd *cobra.Command, url string) (any, error) {
			return gitClient().Head(cmd.Context(), url, ref)
		})

	command.Flags().StringVar(&ref, "ref", "", "the branch")

	return command
}

// newQuadletChanges returns "lpod quadlet changes URL --ref BRANCH --stdin
// --json".
func newQuadletChanges() *cobra.Command {
	var ref string
	var stdin bool

	command := newRepositoryCommand("changes URL --ref BRANCH --stdin --json", "Print whether directories of a branch of a Git repository changed since a commit",
		func(cmd *cobra.Command, url string) (any, error) {
			if err := repository.RequirePathsStdin(stdin); err != nil {
				return nil, err
			}

			paths, err := repository.ReadPaths(cmd.InOrStdin())
			if err != nil {
				return nil, err
			}

			return gitClient().Changes(cmd.Context(), url, ref, paths)
		})

	command.Flags().StringVar(&ref, "ref", "", "the branch")
	command.Flags().BoolVar(&stdin, "stdin", false, `read the paths from stdin, as {"paths": [{"path", "since"}]}, which is the only way they're read`)

	return command
}

// newQuadletTags returns "lpod quadlet tags URL --json".
func newQuadletTags() *cobra.Command {
	return newRepositoryCommand("tags URL --json", "Print the tags of a Git repository, newest version first, without cloning it",
		func(cmd *cobra.Command, url string) (any, error) {
			return gitClient().Tags(cmd.Context(), url)
		})
}

// quadletArgCommands are the quadlet commands whose first word is theirs:
// an application's name, or a repository's URL.
var quadletArgCommands = []string{"install", "fetch", "catalog", "tags", "head", "changes"}

// asQuadletInstall returns "quadlet install APP ..." with APP after "--",
// and the same for the URL of fetch, catalog, tags, head and changes, as
// the bash script takes the word after the command as its own, even one
// such as "-rf", which it refuses as a name or a URL.
func asQuadletInstall(args []string) ([]string, bool) {
	if len(args) < 3 || args[0] != "quadlet" || !slices.Contains(quadletArgCommands, args[1]) || slices.Contains(args[3:], "--") {
		return args, false
	}

	translated := append([]string{"quadlet", args[1]}, args[3:]...)

	return append(translated, "--", args[2]), true
}
