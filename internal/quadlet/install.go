package quadlet

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/systemd"
)

// installTimeout is how long Install waits for Podman and systemd.
const installTimeout = 2 * time.Minute

// applicationPattern is an application's name, which "podman quadlet
// install --application" makes a directory of.
var applicationPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

// quadletExtension ends the name of a Quadlet file, which an application
// isn't named like.
var quadletExtension = regexp.MustCompile(`\.(container|pod|volume|network|kube|image|build)$`)

// ValidApplication checks the name of an application to install.
func ValidApplication(name string) error {
	if !applicationPattern.MatchString(name) || quadletExtension.MatchString(name) {
		return fmt.Errorf("Invalid application name: %s.", name) //nolint:staticcheck // printed as it is
	}

	return nil
}

// InstallOptions are the flags of "lpod quadlet install".
type InstallOptions struct {
	// Replace replaces the application's files when it's installed.
	Replace bool
	// Start starts its units afterwards, without waiting for them.
	Start bool
}

// errInstallStdin is the message for an install without --stdin.
var errInstallStdin = errors.New("Pass the files on stdin, with --stdin.") //nolint:staticcheck // printed as it is

// Installer installs Quadlet applications.
type Installer struct {
	Podman  podman.Client
	Systemd systemd.Client
}

// Install installs files as the application app with "podman quadlet
// install", for "lpod quadlet install APP --stdin --json", and with Start,
// starts the units of its containers, pods, kubes, volumes and networks
// without waiting for them. Podman reloads systemd itself.
func (i Installer) Install(ctx context.Context, app string, files []File, options InstallOptions) error {
	if err := ValidApplication(app); err != nil {
		return err
	}

	work, err := os.MkdirTemp("", "lpod-install-")
	if err != nil {
		return err
	}

	defer func() { _ = os.RemoveAll(work) }()

	// Podman names the application after the directory, and --application
	// says the same...
	dir := filepath.Join(work, app)
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}

	if err := WriteFiles(dir, files); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, installTimeout)
	defer cancel()

	if _, err := i.Podman.Run(ctx, i.Podman.Binary, "quadlet", "install", "--application="+app, "--replace="+strconv.FormatBool(options.Replace), "--", dir); err != nil {
		return err
	}

	if !options.Start {
		return nil
	}

	quadlets, err := i.Podman.Quadlets(ctx)
	if err != nil {
		return err
	}

	var units []string

	for _, quadlet := range quadlets {
		switch quadlet.Ext() {
		case "container", "pod", "kube", "volume", "network":
			if quadlet.App == app && quadlet.UnitName != "" {
				units = append(units, quadlet.UnitName)
			}
		}
	}

	if len(units) == 0 {
		return nil
	}

	return i.Systemd.Act(ctx, "start", false, units...)
}

// RequireStdin refuses an install whose files don't come on stdin.
func RequireStdin(stdin bool) error {
	if !stdin {
		return errInstallStdin
	}

	return nil
}
