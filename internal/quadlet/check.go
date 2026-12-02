package quadlet

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/runner"
)

// checkTimeout is how long Check waits for the generator.
const checkTimeout = time.Minute

// generators are where Podman's packages install the Quadlet generator.
var generators = []string{"/usr/libexec/podman/quadlet", "/usr/lib/podman/quadlet", "/usr/local/libexec/podman/quadlet"}

// errNoGenerator is the message when the Quadlet generator isn't there.
var errNoGenerator = errors.New("The Quadlet generator was not found. Set LPOD_QUADLET_BINARY to its path.") //nolint:staticcheck // printed as it is

// Generator is the Quadlet generator: LPOD_QUADLET_BINARY, or else the first
// of Podman's own places that has it.
func Generator(getenv func(string) string) (string, error) {
	for _, candidate := range append([]string{getenv("LPOD_QUADLET_BINARY")}, generators...) {
		if candidate == "" {
			continue
		}

		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}

	return "", errNoGenerator
}

// Checker runs the Quadlet generator over files.
type Checker struct {
	// Generator is the generator's path (see Generator).
	Generator string
	// Installed is where the installed Quadlets are (Dir), which the files
	// may refer to.
	Installed string
	// User runs the generator for the user's units (-user).
	User   bool
	Stream runner.StreamFunc
}

// Check writes files into a directory of their own, and runs the generator
// with -dryrun over it and the installed Quadlets, for "lpod quadlet check
// --stdin --json". It lists the units the files generate, by the
// SourcePath= the generator gives each unit, and what the generator said
// about the files, by their names in quotes or a path in their directory:
// never about another installed Quadlet whose name merely starts with, or
// contains, one of theirs.
func (c Checker) Check(ctx context.Context, files []File) (contract.QuadletCheck, error) {
	work, err := os.MkdirTemp("", "lpod-check-")
	if err != nil {
		return contract.QuadletCheck{}, err
	}

	defer func() { _ = os.RemoveAll(work) }()

	if err := WriteFiles(work, files); err != nil {
		return contract.QuadletCheck{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	// The generator only reads its directories from the environment, so
	// env sets it for this run...
	args := []string{"QUADLET_UNIT_DIRS=" + work + ":" + c.Installed, c.Generator, "-dryrun"}
	if c.User {
		args = append(args, "-user")
	}

	var stdout, stderr bytes.Buffer

	// The generator exits with 1 when a file has an error, which is what
	// it's run to find...
	if _, err := c.Stream(ctx, nil, &stdout, &stderr, "env", args...); err != nil {
		return contract.QuadletCheck{}, err
	}

	names := make([]string, 0, len(files))
	for _, file := range files {
		names = append(names, file.Name)
	}

	problems := Problems(stderr.String(), work, names)

	return contract.QuadletCheck{
		Contract: contract.Current,
		Valid:    len(problems) == 0,
		Errors:   problems,
		Units:    Units(stdout.String(), work),
		// What the files reach on the host is read from them, not the
		// generator, so it's there for files the generator refuses too...
		HostAccess: HostAccess(files),
	}, nil
}

// unitHeader starts a unit in the generator's dry run, as "---NAME---".
var unitHeader = regexp.MustCompile(`^---(.+)---$`)

// Units are the units in the generator's dry run out whose SourcePath= is
// a file in dir, in the order the generator printed them.
func Units(out, dir string) []string {
	units := []string{}
	unit := ""
	lines := bufio.NewScanner(strings.NewReader(out))
	lines.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)

	for lines.Scan() {
		line := lines.Text()

		if match := unitHeader.FindStringSubmatch(line); match != nil {
			unit = filepath.Base(match[1])

			continue
		}

		source, ok := strings.CutPrefix(line, "SourcePath=")
		if ok && unit != "" && filepath.Dir(source) == dir && !slices.Contains(units, unit) {
			units = append(units, unit)
		}
	}

	return units
}

// generatorPrefix starts every line the generator logs.
var generatorPrefix = regexp.MustCompile(`^quadlet-generator\[[0-9]+\]: `)

// Problems are the lines of the generator's stderr about the files names
// in dir, without the generator's prefix, and with dir left out of the
// paths. The lines that say the generator loads a file aren't problems.
func Problems(stderr, dir string, names []string) []string {
	problems := []string{}

	for line := range strings.SplitSeq(stderr, "\n") {
		line = generatorPrefix.ReplaceAllString(strings.TrimSpace(line), "")

		if line == "" || strings.HasPrefix(line, "Loading source unit file ") || strings.HasPrefix(line, "Loading source drop-in file ") {
			continue
		}

		mentioned := strings.Contains(line, dir+"/")

		for _, name := range names {
			mentioned = mentioned || strings.Contains(line, `"`+name+`"`)
		}

		if mentioned {
			problems = append(problems, strings.ReplaceAll(line, dir+"/", ""))
		}
	}

	return problems
}
