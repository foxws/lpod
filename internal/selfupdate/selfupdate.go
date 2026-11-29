// Package selfupdate implements "lpod self-update [VERSION|BRANCH]
// [--json]": it downloads the installer of a release or a branch and runs
// it for the directory lpod is in, so lpod upgrades in place. The installer
// checks every download of a release against the release's SHA256SUMS.
package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/foxws/lpod/internal/runner"
)

// Where the releases and branches of lpod are.
const (
	Repository = "https://github.com/foxws/lpod"
	Raw        = "https://raw.githubusercontent.com/foxws/lpod"
)

// downloadTimeout is how long the installer's download may take.
const downloadTimeout = 2 * time.Minute

// MaxInstaller is the size of the installer, at most.
const MaxInstaller = 1 << 20

var (
	// releasePattern is a release, such as "v4.3.0" or "4.3.0-rc.1".
	releasePattern = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$`)
	// branchPattern is a branch of the repository, such as "main".
	branchPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)
)

// Target is what to upgrade to.
type Target struct {
	// Name is "latest", a release or a branch, as it was given.
	Name string
	// Branch is the branch, or "" for a release.
	Branch string
	// Installer is where its install.sh is.
	Installer string
}

// Parse reads what to upgrade to: "" or "latest" for the latest release, a
// release, or a branch, which isn't verified, for trying what isn't
// released yet. repository and raw are where releases and branches are
// (Repository and Raw).
func Parse(name, repository, raw string) (Target, error) {
	if name == "" {
		name = "latest"
	}

	switch {
	case name == "latest":
		return Target{Name: name, Installer: repository + "/releases/latest/download/install.sh"}, nil
	case releasePattern.MatchString(name):
		return Target{Name: name, Installer: repository + "/releases/download/v" + strings.TrimPrefix(name, "v") + "/install.sh"}, nil
	case branchPattern.MatchString(name) && !strings.Contains(name, ".."):
		return Target{Name: name, Branch: name, Installer: raw + "/" + name + "/install.sh"}, nil
	}

	return Target{}, fmt.Errorf("%s is neither a release (such as v4.0.0) nor a branch.", name) //nolint:staticcheck // printed as it is
}

// Updater upgrades lpod in place.
type Updater struct {
	// Run downloads the installer with curl or wget, as the installer
	// downloads the release, which needs one of them anyway. That keeps an
	// HTTP client out of lpod's binary.
	Run runner.Func
	// LookPath finds curl or wget (exec.LookPath).
	LookPath func(string) (string, error)
	// Stream runs the installer, and the new lpod for its version.
	Stream runner.StreamFunc
	// Dir is the directory lpod is in, which the installer installs into.
	Dir string
}

// Update downloads target's installer and runs it for Dir. Without asJSON,
// the installer has lpod's stdin, stdout and stderr, so it can ask what it
// needs to. With asJSON, its output goes to stderr and it reads nothing,
// and the new lpod prints its "version --json" on stdout.
func (u Updater) Update(ctx context.Context, target Target, asJSON bool, stdin io.Reader, stdout, stderr io.Writer) error {
	staging, err := os.CreateTemp("", "lpod-install-*.sh")
	if err != nil {
		return err
	}

	defer func() { _ = os.Remove(staging.Name()) }()

	if err := staging.Close(); err != nil {
		return err
	}

	if err := u.download(ctx, target, staging.Name()); err != nil {
		return err
	}

	install := []string{"LPOD_INSTALL_DIR=" + u.Dir, "LPOD_VERSION=" + target.Name, "LPOD_BRANCH=" + target.Branch, "bash", staging.Name()}

	// With --json, stdout is only the new lpod's version...
	installerIn, installerOut := stdin, stdout
	if asJSON {
		installerIn, installerOut = nil, stderr
	}

	code, err := u.Stream(ctx, installerIn, installerOut, stderr, "env", install...)
	if err != nil {
		return err
	}

	if code != 0 {
		return fmt.Errorf("The installer exited with %d.", code) //nolint:staticcheck // printed as it is
	}

	if !asJSON {
		return nil
	}

	// The new lpod says what it is now...
	code, err = u.Stream(ctx, nil, stdout, stderr, filepath.Join(u.Dir, "lpod"), "version", "--json")
	if err == nil && code != 0 {
		err = fmt.Errorf("The new lpod exited with %d.", code) //nolint:staticcheck // printed as it is
	}

	return err
}

// download writes target's installer to path, with curl or else wget,
// and fails when there's no such release or branch, before anything runs.
func (u Updater) download(ctx context.Context, target Target, path string) error {
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()

	var err error

	switch {
	case u.found("curl"):
		_, err = u.Run(ctx, "curl", "-fsSL", "--retry", "3", "--max-filesize", strconv.Itoa(MaxInstaller), "-o", path, "--", target.Installer)
	case u.found("wget"):
		_, err = u.Run(ctx, "wget", "-q", "-O", path, "--", target.Installer)
	default:
		return errors.New("Neither curl nor wget is installed.") //nolint:staticcheck // printed as it is
	}

	if info, statErr := os.Stat(path); err != nil || statErr != nil || info.Size() == 0 {
		if target.Branch != "" {
			return fmt.Errorf("Could not download lpod from the branch %s: there's no such branch.", target.Branch) //nolint:staticcheck // printed as it is
		}

		return fmt.Errorf("Could not download lpod %s: there's no such release.", target.Name) //nolint:staticcheck // printed as it is
	}

	return nil
}

// found says whether the command name is on the PATH.
func (u Updater) found(name string) bool {
	lookPath := u.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}

	_, err := lookPath(name)

	return err == nil
}

// Dir is the directory the running lpod is in, after following symlinks,
// where it upgrades itself.
func Dir() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}

	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return "", err
	}

	return filepath.Dir(resolved), nil
}
