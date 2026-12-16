package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/quadlet"
	"github.com/foxws/lpod/internal/runner"
	"github.com/foxws/lpod/internal/systemd"
)

// newRoot returns the "lpod" command with the commands lpod implements in
// Go under it. A cobra command is much like an Artisan command class in
// Laravel: its Use is the signature, and RunE is the handle method.
func newRoot(stdout io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:     "lpod",
		Short:   "Run Podman Quadlet applications",
		Version: version,
		// lpod prints its own errors, once, without the usage...
		SilenceErrors:     true,
		SilenceUsage:      true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
		// A command that removes something lpod.conf protects stops here...
		PersistentPreRunE: checkProtected,
	}

	root.SetOut(stdout)
	root.SetFlagErrorFunc(flagError)
	root.SetVersionTemplate("lpod {{.Version}}\n")
	root.AddCommand(newVersion(), newHost(), newAutoUpdate(), newEvents(), newJournal(), newSettings(), newApps(), newApp(), newContainer(), newImage(), newVolume(), newNetwork(), newSecret(), newQuadlet(), newProxy(), newSelfUpdate(), newDoctor())
	root.AddCommand(newListings()...)
	root.AddCommand(newPassThroughs()...)
	root.SetUsageTemplate(root.UsageTemplate() + actionsHelp(root))

	return root
}

// groupOnly marks a command that only prints its usage, such as "lpod APP
// mount", so "lpod help" lists its subcommands instead.
const groupOnly = "lpod/group-only"

// actionsHelp lists the actions of "lpod APP ACTION --json" and "lpod
// container NAME ACTION --json" for "lpod help", which the hidden commands
// they run as leave out.
func actionsHelp(root *cobra.Command) string {
	var help strings.Builder

	for _, group := range []struct{ hidden, title, name, placeholder string }{
		{appCommand, "Application actions", "APP", "APP"},
		{containerCommand, "Container actions", "container NAME", "NAME"},
	} {
		command, _, err := root.Find([]string{group.hidden})
		if err != nil || command == root {
			continue
		}

		fmt.Fprintf(&help, "{{if not .HasParent}}\n%s:\n", group.title)

		for _, action := range actionLines(command, "lpod "+group.name, group.placeholder) {
			fmt.Fprintf(&help, "  %s\n", action)
		}

		help.WriteString("{{end}}")
	}

	return help.String()
}

// actionLines are "lpod APP status --json  Show ..." for every action under
// command, and their subcommands, with the application or container named
// once, after lpod: prefix ends with it, so placeholder, such as "APP",
// leaves their usages.
func actionLines(command *cobra.Command, prefix, placeholder string) []string {
	var lines []string

	width := 0
	usages := map[*cobra.Command]string{}

	var walk func(*cobra.Command, string)
	walk = func(c *cobra.Command, path string) {
		for _, sub := range c.Commands() {
			if sub.Hidden || sub.Name() == "help" {
				continue
			}

			words := strings.Fields(sub.Use)
			usage := prefix + path + " " + words[0]

			for _, word := range words[1:] {
				if word != placeholder {
					usage += " " + word
				}
			}

			if sub.Runnable() && sub.Annotations[groupOnly] == "" {
				usages[sub] = usage
				width = max(width, len(usage))
			}

			walk(sub, path+" "+words[0])
		}
	}

	walk(command, "")

	order := []*cobra.Command{}
	var collect func(*cobra.Command)
	collect = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			if _, ok := usages[sub]; ok {
				order = append(order, sub)
			}

			collect(sub)
		}
	}

	collect(command)

	for _, sub := range order {
		lines = append(lines, usages[sub]+strings.Repeat(" ", width-len(usages[sub])+2)+sub.Short)
	}

	return lines
}

// rootful says whether lpod runs as root, which manages the system's
// Quadlets instead of the user's.
func rootful() bool {
	return os.Geteuid() == 0
}

// clients returns the Podman and systemd clients for the host lpod runs on.
func clients() (podman.Client, systemd.Client) {
	podmanClient := podman.New(os.Getenv, runner.Exec)
	podmanClient.UnitName = quadlet.UnitNamer(quadlet.SearchDirs(rootful()))

	return podmanClient, systemd.New(rootful(), runner.Exec)
}

// unknownFlag finds the flag in pflag's "unknown flag: --tty" and "unknown
// shorthand flag: 'r' in -rf".
var unknownFlag = regexp.MustCompile(`^unknown (?:flag: (\S+)|shorthand flag: '.' in (\S+))$`)

// flagError says what was wrong with a command's flags, as the bash script
// says it, such as "Unknown option: --tty", which Pods shows.
func flagError(_ *cobra.Command, err error) error {
	match := unknownFlag.FindStringSubmatch(err.Error())
	if match == nil {
		return err
	}

	return errors.New("Unknown option: " + match[1] + match[2]) //nolint:staticcheck // printed as it is
}
