package applications

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/systemd"
)

// editHost is an application demo installed in its own directory, with
// demo-app and demo-valkey, and glance installed on its own, whose podman
// and systemctl calls are recorded.
type editHost struct {
	dir    string
	app    Resolved
	glance Resolved
	calls  []string
}

func newEditHost(t *testing.T) *editHost {
	t.Helper()

	dir := t.TempDir()
	h := &editHost{dir: dir}

	for _, name := range []string{"demo/demo-app.container", "demo/demo-valkey.container", "glance.container"} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte("[Container]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	h.app = Resolved{Name: "demo", Quadlets: []podman.Quadlet{
		{Name: "demo-app.container", UnitName: "demo-app.service", Path: filepath.Join(dir, "demo", "demo-app.container"), App: "demo"},
		{Name: "demo-valkey.container", UnitName: "demo-valkey.service", Path: filepath.Join(dir, "demo", "demo-valkey.container"), App: "demo"},
	}}
	h.glance = Resolved{Name: "glance", Quadlets: []podman.Quadlet{{Name: "glance.container", UnitName: "glance.service", Path: filepath.Join(dir, "glance.container")}}}

	return h
}

func (h *editHost) editor() Editor {
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		h.calls = append(h.calls, strings.Join(append([]string{name}, args...), " "))

		return nil, nil
	}

	return Editor{Podman: podman.Client{Binary: "podman", Run: run}, Systemd: systemd.New(false, run)}
}

func TestWriteDropin(t *testing.T) {
	h := newEditHost(t)

	payload, err := h.editor().WriteDropin(context.Background(), h.app, "demo-app.container.d/memory.conf", strings.NewReader("[Container]\nMemory=1g"))
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(h.dir, "demo", "demo-app.container.d", "memory.conf")
	if payload.File.Path != path || payload.File.Content != "[Container]\nMemory=1g" {
		t.Errorf("got %+v", payload)
	}

	if info, _ := os.Stat(path); info.Mode().Perm() != 0o644 {
		t.Errorf("wrote it as %v", info.Mode())
	}

	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("left %d files", len(entries))
	}

	if strings.Join(h.calls, "\n") != "systemctl --user daemon-reload" {
		t.Errorf("ran %q", h.calls)
	}
}

func TestWriteDropinRefusesAndWritesNothing(t *testing.T) {
	h := newEditHost(t)
	elsewhere := t.TempDir()

	if err := os.Symlink(elsewhere, filepath.Join(h.dir, "demo", "demo-valkey.container.d")); err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{
		"demo-app.container.d/lpod-ondemand.conf": "demo-app.container.d/lpod-ondemand.conf was written by lpod, so lpod's own command changes it.",
		"demo-app.container.d/../../x.conf":       "demo-app.container.d/../../x.conf isn't a file of demo.",
		"demo-app.container.d/sub/x.conf":         "demo-app.container.d/sub/x.conf isn't a file of demo.",
		"demo-app.container.d/x.txt":              "demo-app.container.d/x.txt isn't a file of demo.",
		"demo-app.container.d/.x.conf":            "demo-app.container.d/.x.conf isn't a file of demo.",
		"glance.container.d/x.conf":               "glance.container.d/x.conf isn't a file of demo.",
		"demo-valkey.container.d/x.conf":          "demo-valkey.container.d/x.conf is a symlink, which lpod leaves alone.",
		"../x.conf":                               "../x.conf isn't a file of demo.",
	} {
		if _, err := h.editor().WriteDropin(context.Background(), h.app, name, strings.NewReader("[Container]\n")); err == nil || err.Error() != want {
			t.Errorf("%s: got %v", name, err)
		}
	}

	if _, err := h.editor().WriteDropin(context.Background(), h.app, "demo-app.container.d/big.conf", strings.NewReader(strings.Repeat("#", MaxDropin+1))); err != errDropinSize {
		t.Errorf("got %v for a large drop-in", err)
	}

	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 || len(h.calls) != 0 {
		t.Errorf("wrote %d files there, ran %q", len(entries), h.calls)
	}

	if _, err := os.Stat(filepath.Join(h.dir, "demo", "demo-app.container.d")); err == nil {
		t.Error("made the drop-in directory for nothing")
	}
}

func TestRemoveFilesOfAnApplicationStopsAndRemovesEachQuadlet(t *testing.T) {
	h := newEditHost(t)
	e := h.editor()
	_, _ = e.WriteDropin(context.Background(), h.app, "demo-app.container.d/old.conf", strings.NewReader("[Container]\n"))
	h.calls = nil

	payload, err := e.RemoveFiles(context.Background(), h.app, []string{"demo-valkey.container", "demo-app.container.d/old.conf"})
	if err != nil {
		t.Fatal(err)
	}

	if strings.Join(payload.Removed, " ") != "demo-valkey.container demo-app.container.d/old.conf" {
		t.Errorf("got %+v", payload)
	}

	for _, path := range []string{"demo/demo-valkey.container", "demo/demo-app.container.d/old.conf"} {
		if _, err := os.Stat(filepath.Join(h.dir, path)); err == nil {
			t.Errorf("kept %s", path)
		}
	}

	if _, err := os.Stat(filepath.Join(h.dir, "demo", "demo-app.container")); err != nil {
		t.Error("removed the application's other Quadlet")
	}

	want := "systemctl --user stop -- demo-valkey.service\nsystemctl --user daemon-reload"
	if strings.Join(h.calls, "\n") != want {
		t.Errorf("ran\n%s", strings.Join(h.calls, "\n"))
	}
}

func TestRemoveFilesOfAQuadletOnItsOwnGoesThroughPodman(t *testing.T) {
	h := newEditHost(t)

	if _, err := h.editor().RemoveFiles(context.Background(), h.glance, []string{"glance.container"}); err != nil {
		t.Fatal(err)
	}

	if strings.Join(h.calls, "\n") != "podman quadlet rm --force -- glance.container\nsystemctl --user daemon-reload" {
		t.Errorf("ran %q", h.calls)
	}
}

func TestRemoveFilesRemovesNothingWhenOneNameIsWrong(t *testing.T) {
	for _, removed := range [][]string{{"demo-valkey.container", "glance.container"}, {"demo-valkey.container", "demo-app.container.d/gone.conf"}, {"demo-valkey.container", "demo-app.container.d/lpod-timer.conf"}, {}} {
		h := newEditHost(t)

		if _, err := h.editor().RemoveFiles(context.Background(), h.app, removed); err == nil {
			t.Errorf("%q: removed them", removed)
		}

		if _, err := os.Stat(filepath.Join(h.dir, "demo", "demo-valkey.container")); err != nil || len(h.calls) != 0 {
			t.Errorf("%q: removed something, ran %q", removed, h.calls)
		}
	}
}

func TestAddSecret(t *testing.T) {
	h := newEditHost(t)

	if err := h.editor().AddSecret(context.Background(), h.app, "demo-key", SecretOptions{Type: "env", Target: "APP_KEY"}); err != nil {
		t.Fatal(err)
	}

	content, _ := os.ReadFile(filepath.Join(h.dir, "demo", "demo-app.container.d", "lpod-secret-demo-key.conf"))
	if string(content) != "[Container]\nSecret=demo-key,type=env,target=APP_KEY\n" {
		t.Errorf("wrote %q", content)
	}

	_ = h.editor().AddSecret(context.Background(), h.app, "demo-cert", SecretOptions{Type: "mount"})
	content, _ = os.ReadFile(filepath.Join(h.dir, "demo", "demo-app.container.d", "lpod-secret-demo-cert.conf"))

	if string(content) != "[Container]\nSecret=demo-cert,type=mount,target=demo-cert\n" {
		t.Errorf("wrote %q", content)
	}

	for _, c := range []struct {
		name    string
		options SecretOptions
		want    string
	}{
		{"../x", SecretOptions{Type: "env", Target: "X"}, "Invalid secret name: ../x."},
		{"x", SecretOptions{Type: "env", Target: "1X"}, "An env secret needs --target with an environment variable name."},
		{"x", SecretOptions{Type: "env"}, "An env secret needs --target with an environment variable name."},
		{"x", SecretOptions{Type: "mount", Target: "a b"}, "Invalid mount target: a b."},
		{"x", SecretOptions{Type: "mount", Target: "../../etc/x"}, "Invalid mount target: ../../etc/x."},
		{"x", SecretOptions{Type: "file"}, "Unknown type: file. Use env or mount."},
	} {
		if err := h.editor().AddSecret(context.Background(), h.app, c.name, c.options); err == nil || err.Error() != c.want {
			t.Errorf("%s %+v: got %v", c.name, c.options, err)
		}
	}
}
