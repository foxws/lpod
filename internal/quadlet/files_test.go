package quadlet

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/systemd"
)

func TestReadFiles(t *testing.T) {
	files, err := ReadFiles(strings.NewReader(`{"files": [{"name": "hello.container", "content": "[Container]\n"}, {"name": "hello.env", "content": "A=1\n"}]}`))
	if err != nil || len(files) != 2 || files[1].Content != "A=1\n" {
		t.Errorf("got %+v, %v", files, err)
	}

	for document, want := range map[string]string{
		`{"files": []}`: `Pass {"files": [{"name": ..., "content": ...}]} on stdin.`,
		`not json`:      `Pass {"files": [{"name": ..., "content": ...}]} on stdin.`,
		`{"files": [{"name": "../hello.container", "content": ""}]}`:                   "Invalid Quadlet file name: ../hello.container.",
		`{"files": [{"name": "hello.container.d/lpod-ondemand.conf", "content": ""}]}`: "Invalid Quadlet file name: hello.container.d/lpod-ondemand.conf.",
		`{"files": [{"name": ".hidden.container", "content": ""}]}`:                    "Invalid Quadlet file name: .hidden.container.",
		`{"files": [{"name": "a.container", "content": ""}, {"name": "a.container"}]}`: "a.container is on stdin twice.",
	} {
		if _, err := ReadFiles(strings.NewReader(document)); err == nil || err.Error() != want {
			t.Errorf("%s: got %v, want %s", document, err, want)
		}
	}

	if _, err := ReadFiles(strings.NewReader(`{"files": [{"name": "a.container", "content": "` + strings.Repeat("a", MaxDocument) + `"}]}`)); err == nil || !strings.Contains(err.Error(), "more than 4 MiB") {
		t.Errorf("got %v for a large document", err)
	}
}

func TestWriteFilesByteForByte(t *testing.T) {
	dir := t.TempDir()
	content := "[Container]\nExec=sh -c 'echo \"$HOME\" $(id)'"

	if err := WriteFiles(dir, []File{{Name: "hello.container", Content: content}}); err != nil {
		t.Fatal(err)
	}

	if got, _ := os.ReadFile(filepath.Join(dir, "hello.container")); string(got) != content {
		t.Errorf("wrote %q", got)
	}

	// A file that's there already isn't written over...
	if err := WriteFiles(dir, []File{{Name: "hello.container"}}); err == nil {
		t.Error("wrote over a file")
	}
}

func TestUnitsAreTheFilesByTheirSourcePath(t *testing.T) {
	out := "---hello.service---\n[Unit]\nSourcePath=/tmp/lpod-check-1/hello.container\n\n" +
		"---hello-world.service---\n[Unit]\nSourcePath=/home/blue/.config/containers/systemd/hello-world.container\n\n" +
		"---web.service---\n[Unit]\nSourcePath=/tmp/lpod-check-1/hello-web.container\n\n" +
		"---/run/user/1000/systemd/generator/hello-data-volume.service---\n[Unit]\nSourcePath=/tmp/lpod-check-1/hello-data.volume\n"

	if got := strings.Join(Units(out, "/tmp/lpod-check-1"), " "); got != "hello.service web.service hello-data-volume.service" {
		t.Errorf("got %s", got)
	}
}

func TestProblemsAreAboutTheFilesOnly(t *testing.T) {
	stderr := strings.Join([]string{
		"quadlet-generator[4242]: Loading source unit file /tmp/lpod-check-1/hello.container",
		`quadlet-generator[4242]: converting "hello.container": unsupported key 'Imagee' in group 'Container'`,
		`quadlet-generator[4242]: converting "xhello.container": unsupported key 'Imagee' in group 'Container'`,
		`quadlet-generator[4242]: converting "hello-world.container": requested Quadlet unit gone.network was not found`,
		`quadlet-generator[4242]: error loading "/tmp/lpod-check-1/hello.container.d/a.conf", permission denied`,
		"",
	}, "\n")

	got := Problems(stderr, "/tmp/lpod-check-1", []string{"hello.container"})
	want := []string{`converting "hello.container": unsupported key 'Imagee' in group 'Container'`, `error loading "hello.container.d/a.conf", permission denied`}

	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got %q", got)
	}
}

func TestCheckRunsTheGeneratorOverTheFilesAndTheInstalledQuadlets(t *testing.T) {
	var call string

	checker := Checker{
		Generator: "/usr/libexec/podman/quadlet",
		Installed: "/home/blue/.config/containers/systemd",
		User:      true,
		Stream: func(_ context.Context, _ io.Reader, stdout, stderr io.Writer, name string, args ...string) (int, error) {
			call = strings.Join(append([]string{name}, args...), " ")
			work := strings.TrimPrefix(strings.Split(args[0], ":")[0], "QUADLET_UNIT_DIRS=")

			if _, err := os.Stat(filepath.Join(work, "hello.container")); err != nil {
				t.Errorf("the file isn't there: %v", err)
			}

			_, _ = io.WriteString(stdout, "---hello.service---\n[Unit]\nSourcePath="+work+"/hello.container\n")
			_, _ = io.WriteString(stderr, "quadlet-generator[1]: Loading source unit file "+work+"/hello.container\n")

			return 0, nil
		},
	}

	result, err := checker.Check(context.Background(), []File{{Name: "hello.container", Content: "[Container]\n"}})
	if err != nil || !result.Valid || strings.Join(result.Units, " ") != "hello.service" || len(result.Errors) != 0 {
		t.Errorf("got %+v, %v", result, err)
	}

	if !strings.HasPrefix(call, "env QUADLET_UNIT_DIRS=") || !strings.HasSuffix(call, ":/home/blue/.config/containers/systemd /usr/libexec/podman/quadlet -dryrun -user") {
		t.Errorf("ran %q", call)
	}
}

func TestGenerator(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "quadlet")

	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	getenv := func(string) string { return path }
	if got, err := Generator(getenv); err != nil || got != path {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestValidApplication(t *testing.T) {
	for _, name := range []string{"hello", "pods-dev", "a.b_c"} {
		if err := ValidApplication(name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	for _, name := range []string{"-rf", "../hello", "hello/world", "hello.container", "", "a@b"} {
		if err := ValidApplication(name); err == nil || err.Error() != "Invalid application name: "+name+"." {
			t.Errorf("%q: got %v", name, err)
		}
	}
}

func TestInstall(t *testing.T) {
	var calls []string
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		call := strings.Join(append([]string{name}, args...), " ")
		calls = append(calls, call)

		if strings.Contains(call, "quadlet install") {
			if _, err := os.Stat(filepath.Join(args[len(args)-1], "hello.container")); err != nil {
				t.Errorf("the file isn't there: %v", err)
			}
		}

		if strings.Contains(call, "quadlet list") {
			return []byte(`[{"Name": "hello.container", "UnitName": "hello.service", "App": "hello"}, {"Name": "hello.image", "UnitName": "hello-image.service", "App": "hello"},
				{"Name": "hello-data.volume", "UnitName": "hello-data-volume.service", "App": "hello"}, {"Name": "demo.container", "UnitName": "demo.service", "App": "demo"}]`), nil
		}

		return nil, nil
	}

	installer := Installer{Podman: podman.Client{Binary: "podman", Run: run}, Systemd: systemd.New(false, run)}

	if err := installer.Install(context.Background(), "hello", []File{{Name: "hello.container"}}, InstallOptions{Replace: true, Start: true}); err != nil {
		t.Fatal(err)
	}

	if len(calls) != 3 || !strings.HasPrefix(calls[0], "podman quadlet install --application=hello --replace=true -- /") || !strings.HasSuffix(calls[0], "/hello") ||
		calls[2] != "systemctl --user --no-block start -- hello.service hello-data-volume.service" {
		t.Errorf("ran\n%s", strings.Join(calls, "\n"))
	}
}
