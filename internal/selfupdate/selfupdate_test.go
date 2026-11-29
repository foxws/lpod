package selfupdate

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/runner"
)

func TestParse(t *testing.T) {
	for name, want := range map[string]Target{
		"":            {Name: "latest", Installer: "R/releases/latest/download/install.sh"},
		"latest":      {Name: "latest", Installer: "R/releases/latest/download/install.sh"},
		"v4.3.0":      {Name: "v4.3.0", Installer: "R/releases/download/v4.3.0/install.sh"},
		"4.3.0-rc.1":  {Name: "4.3.0-rc.1", Installer: "R/releases/download/v4.3.0-rc.1/install.sh"},
		"main":        {Name: "main", Branch: "main", Installer: "W/main/install.sh"},
		"feature/x.y": {Name: "feature/x.y", Branch: "feature/x.y", Installer: "W/feature/x.y/install.sh"},
	} {
		if got, err := Parse(name, "R", "W"); err != nil || got != want {
			t.Errorf("Parse(%q) = %+v, %v", name, got, err)
		}
	}

	for _, name := range []string{"../etc", "a..b", "-x", "/main", "with space", strings.Repeat("a", 101)} {
		if _, err := Parse(name, "R", "W"); err == nil || err.Error() != name+" is neither a release (such as v4.0.0) nor a branch." {
			t.Errorf("Parse(%q) = %v", name, err)
		}
	}
}

// installer is a script that installs a new lpod into LPOD_INSTALL_DIR,
// which prints its version, and says what it was given.
const installer = `#!/usr/bin/env bash
echo "Installing lpod (${LPOD_VERSION}) to ${LPOD_INSTALL_DIR}, branch '${LPOD_BRANCH}'"
printf '#!/bin/sh\necho "{\\"contract\\": 1, \\"lpod\\": \\"4.3.0\\"}"\n' > "${LPOD_INSTALL_DIR}/lpod"
chmod +x "${LPOD_INSTALL_DIR}/lpod"
`

// fakeCurl answers curl for the installers at R/releases/download/v4.3.0
// and W/main, with script, and fails like curl -f for any other, recording
// each call.
func fakeCurl(script string, calls *[]string) Updater {
	return Updater{
		LookPath: func(name string) (string, error) {
			if name == "curl" {
				return "/usr/bin/curl", nil
			}

			return "", errors.New("not found")
		},
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			*calls = append(*calls, strings.Join(append([]string{name}, args...), " "))
			url, path := args[len(args)-1], args[len(args)-3]

			switch url {
			case "R/releases/download/v4.3.0/install.sh", "W/main/install.sh", "R/releases/latest/download/install.sh":
				return nil, os.WriteFile(path, []byte(script), 0o600)
			}

			return nil, errors.New("curl: (22) The requested URL returned error: 404")
		},
		Stream: runner.Stream,
	}
}

func TestUpdateWithJSON(t *testing.T) {
	var calls []string
	dir := t.TempDir()
	updater := fakeCurl(installer, &calls)
	updater.Dir = dir

	target, _ := Parse("v4.3.0", "R", "W")

	var stdout, stderr bytes.Buffer
	if err := updater.Update(context.Background(), target, true, strings.NewReader("no"), &stdout, &stderr); err != nil {
		t.Fatal(err, stderr.String())
	}

	if stdout.String() != "{\"contract\": 1, \"lpod\": \"4.3.0\"}\n" {
		t.Errorf("printed %q", stdout.String())
	}

	if stderr.String() != "Installing lpod (v4.3.0) to "+dir+", branch ''\n" {
		t.Errorf("the installer said %q", stderr.String())
	}

	if !strings.HasPrefix(calls[0], "curl -fsSL --retry 3 --max-filesize 1048576 -o /") || !strings.HasSuffix(calls[0], " -- R/releases/download/v4.3.0/install.sh") {
		t.Errorf("ran %q", calls[0])
	}
}

func TestUpdateOfABranchWithoutJSON(t *testing.T) {
	var calls []string
	dir := t.TempDir()
	updater := fakeCurl(installer, &calls)
	updater.Dir = dir

	target, _ := Parse("main", "R", "W")

	var stdout bytes.Buffer
	if err := updater.Update(context.Background(), target, false, nil, &stdout, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}

	if stdout.String() != "Installing lpod (main) to "+dir+", branch 'main'\n" {
		t.Errorf("printed %q", stdout.String())
	}

	if _, err := os.Stat(filepath.Join(dir, "lpod")); err != nil {
		t.Error("installed nothing")
	}
}

func TestUpdateOfWhatIsntThere(t *testing.T) {
	var calls []string
	updater := fakeCurl(installer, &calls)
	updater.Dir = t.TempDir()

	for name, want := range map[string]string{
		"v9.9.9": "Could not download lpod v9.9.9: there's no such release.",
		"gone":   "Could not download lpod from the branch gone: there's no such branch.",
	} {
		target, _ := Parse(name, "R", "W")

		if err := updater.Update(context.Background(), target, true, nil, &bytes.Buffer{}, &bytes.Buffer{}); err == nil || err.Error() != want {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestUpdateFailsWhenTheInstallerDoes(t *testing.T) {
	var calls []string
	updater := fakeCurl("echo 'SHA256SUMS does not match' >&2; exit 1\n", &calls)
	updater.Dir = t.TempDir()
	target, _ := Parse("latest", "R", "W")

	var stderr bytes.Buffer
	if err := updater.Update(context.Background(), target, true, nil, &bytes.Buffer{}, &stderr); err == nil || err.Error() != "The installer exited with 1." {
		t.Errorf("got %v", err)
	}

	if stderr.String() != "SHA256SUMS does not match\n" {
		t.Errorf("the installer said %q", stderr.String())
	}
}

func TestUpdateWithWgetOrNeither(t *testing.T) {
	var calls []string
	updater := fakeCurl(installer, &calls)
	updater.Dir = t.TempDir()
	updater.LookPath = func(name string) (string, error) {
		if name == "wget" {
			return "/usr/bin/wget", nil
		}

		return "", errors.New("not found")
	}

	target, _ := Parse("main", "R", "W")
	_ = updater.Update(context.Background(), target, true, nil, &bytes.Buffer{}, &bytes.Buffer{})

	if !strings.HasPrefix(calls[0], "wget -q -O /") || !strings.HasSuffix(calls[0], " -- W/main/install.sh") {
		t.Errorf("ran %q", calls[0])
	}

	updater.LookPath = func(string) (string, error) { return "", errors.New("not found") }
	if err := updater.Update(context.Background(), target, true, nil, &bytes.Buffer{}, &bytes.Buffer{}); err == nil || err.Error() != "Neither curl nor wget is installed." {
		t.Errorf("got %v", err)
	}
}
