package applications

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/quadlet"
	"github.com/foxws/lpod/internal/systemd"
	"github.com/foxws/lpod/internal/timers"
)

// installed writes each of files into dir, and returns them as installed
// Quadlets of their applications: "APP/NAME" for an application, or NAME
// on its own.
func installed(t *testing.T, dir string, files map[string]string) []podman.Quadlet {
	t.Helper()

	var quadlets []podman.Quadlet

	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}

		app, base := "", name
		if a, b, ok := strings.Cut(name, "/"); ok {
			app, base = a, b
		}

		quadlets = append(quadlets, podman.Quadlet{Name: base, UnitName: strings.TrimSuffix(base, filepath.Ext(base)) + ".service", Path: path, App: app})
	}

	return quadlets
}

func TestOwnedByKeepsWhatAnotherApplicationUsesHoweverItsWritten(t *testing.T) {
	dir := t.TempDir()
	quadlets := installed(t, dir, map[string]string{
		"demo/demo-app.container": "[Container]\nImage=ghcr.io/example/demo:4\nImage=docker.io/library/valkey:9\nVolume=demo-data.volume:/data\nVolume=demo-cache:/cache\n" +
			"Volume=/srv/media:/media\nVolume=shared:/shared\nMount=type=volume,source=demo-logs,target=/logs\nSecret=demo-key,type=env,target=K\nSecret=shared-key\n",
		"demo/demo-data.volume":     "[Volume]\n",
		"demo/demo-build.container": "[Container]\nImage=demo.build\n",
		"glance.container":          "[Container]\nImage = \"docker.io/library/valkey:9\"\n[Unit]\nVolume=shared:/x\n[Container]\nMount=type=volume,source=demo-data.volume,target=/data\nSecret=shared-key\n",
	})

	owned := OwnedBy("demo", quadlet.Load(quadlets, nil))

	if strings.Join(owned.Volumes, " ") != "demo-cache demo-logs" {
		t.Errorf("got the volumes %q", owned.Volumes)
	}

	if strings.Join(owned.Images, " ") != "ghcr.io/example/demo:4" {
		t.Errorf("got the images %q", owned.Images)
	}

	if strings.Join(owned.Secrets, " ") != "demo-key" {
		t.Errorf("got the secrets %q", owned.Secrets)
	}
}

func TestOwnedByOnlyTakesPlainNames(t *testing.T) {
	dir := t.TempDir()
	quadlets := installed(t, dir, map[string]string{
		"evil/evil-app.container": "[Container]\nImage=--all\nImage=docker.io/library/alpine:3\nVolume=-rf:/srv\nVolume=evil-data:/data\nSecret=--all,type=env\nSecret=evil-key,type=env\n",
	})

	owned := OwnedBy("evil", quadlet.Load(quadlets, nil))

	if strings.Join(owned.Volumes, " ") != "evil-data" || strings.Join(owned.Images, " ") != "docker.io/library/alpine:3" || strings.Join(owned.Secrets, " ") != "evil-key" {
		t.Errorf("got %+v", owned)
	}
}

func TestRemove(t *testing.T) {
	dir := t.TempDir()
	quadlets := installed(t, dir, map[string]string{
		"demo/demo-app.container": "[Container]\nImage=ghcr.io/example/demo:4\nVolume=demo-cache:/cache\nSecret=demo-key\n",
		"demo.container":          "[Container]\nImage=docker.io/library/alpine:3\n",
	})

	var calls []string
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(append([]string{name}, args...), " "))

		return nil, nil
	}

	systemdClient := systemd.New(false, run)
	remover := Remover{
		Editor: Editor{Podman: podman.Client{Binary: "podman", Run: run}, Systemd: systemdClient},
		Timers: timers.Machine{Systemd: systemdClient, Dir: t.TempDir()},
	}

	app := Resolved{Name: "demo", Quadlets: quadlets}

	if err := remover.Remove(context.Background(), app, quadlets, RemoveOptions{Volumes: true, Images: true, Secrets: true}); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"systemctl --user daemon-reload",
		"podman quadlet rm --force --recursive -- demo",
		"podman quadlet rm --force -- demo.container",
		"podman volume rm -- demo-cache",
		"podman image rm -- docker.io/library/alpine:3",
		"podman image rm -- ghcr.io/example/demo:4",
		"podman secret rm -- demo-key",
	}

	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("ran\n%s", strings.Join(calls, "\n"))
	}
}
