package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/foxws/lpod/internal/config"
	"github.com/foxws/lpod/internal/host"
)

// protectAnnotation marks a command, or one of its flags, that removes
// something of a category "protect" in lpod.conf can turn off, such as
// "volumes" for "lpod volume rm".
const protectAnnotation = "lpod/protect"

// removing says what a category's commands remove, for the message.
var removing = map[string]string{
	"apps":       "applications",
	"volumes":    "volumes",
	"images":     "images",
	"containers": "containers",
	"networks":   "networks",
	"secrets":    "secrets",
	"files":      "applications' files",
}

// protect marks command as removing category, and returns it.
func protect(command *cobra.Command, category string) *cobra.Command {
	if command.Annotations == nil {
		command.Annotations = map[string]string{}
	}

	command.Annotations[protectAnnotation] = category

	return command
}

// protectFlag marks command's flag as removing category, such as "lpod
// APP remove --volumes", which lpod refuses when only volumes are
// protected.
func protectFlag(command *cobra.Command, flag, category string) {
	_ = command.Flags().SetAnnotation(flag, protectAnnotation, []string{category})
}

// categories are what command, with the flags it was given, removes.
func categories(command *cobra.Command) []string {
	var found []string

	if category := command.Annotations[protectAnnotation]; category != "" {
		found = append(found, category)
	}

	// Visit only walks the flags that were given...
	command.Flags().Visit(func(flag *pflag.Flag) {
		if marked := flag.Annotations[protectAnnotation]; len(marked) > 0 && flag.Value.String() == "true" {
			found = append(found, marked...)
		}
	})

	return found
}

// checkProtected refuses command when it removes something lpod.conf
// protects, before it reads or changes anything on the host. Only such a
// command reads the config file.
func checkProtected(command *cobra.Command, _ []string) error {
	found := categories(command)
	if len(found) == 0 {
		return nil
	}

	conf, err := config.Load(os.Getenv, rootful())
	if err != nil {
		return err
	}

	for _, category := range found {
		if conf.Protects(category) {
			return fmt.Errorf("Removing %s is turned off: protect has %s in %s.", removing[category], category, host.HomePath(conf.Path, os.Getenv("HOME"))) //nolint:staticcheck // printed as it is
		}
	}

	return nil
}
