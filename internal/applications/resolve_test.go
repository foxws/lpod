package applications

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/journal"
	"github.com/foxws/lpod/internal/podman"
)

func TestResolveFindsTheApplicationByItsNameOrAQuadlet(t *testing.T) {
	quadlets := []podman.Quadlet{
		{Name: "immich-server.container", UnitName: "immich-server.service", App: "immich"},
		{Name: "immich-library.volume", UnitName: "immich-library-volume.service", App: "immich"},
		{Name: "immich.pod", UnitName: "immich-pod.service", App: "immich"},
		{Name: "notes.volume", UnitName: "notes-volume.service"},
	}

	for _, name := range []string{"immich", "immich-server", "immich-library"} {
		found, err := resolve(quadlets, name)
		if err != nil {
			t.Fatal(err)
		}

		if found.Name != "immich" || len(found.Quadlets) != 3 || strings.Join(found.Services, " ") != "immich-server.service immich-pod.service" || found.Main != "immich-pod.service" {
			t.Errorf("resolve(%q) = %+v", name, found)
		}
	}

	if _, err := resolve(quadlets, "ghost"); err == nil || err.Error() != "No application or Quadlet named ghost is installed." {
		t.Errorf("got %v for ghost", err)
	}

	if _, err := resolve(quadlets, "notes"); err == nil || err.Error() != "notes has no container, pod or kube Quadlet." {
		t.Errorf("got %v for notes", err)
	}
}

func TestResolveTakesTheShortestContainerAsTheMainUnitWithoutAPod(t *testing.T) {
	found, err := resolve([]podman.Quadlet{
		{Name: "shop-queue.container", UnitName: "shop-queue.service", App: "shop"},
		{Name: "shop.container", UnitName: "shop.service", App: "shop"},
		{Name: "shop-db.container", UnitName: "shop-db.service", App: "shop"},
	}, "shop")

	if err != nil || found.Main != "shop.service" {
		t.Errorf("got %+v, %v, want shop.service", found, err)
	}
}

func TestFilesListsEachQuadletWithItsOwnDropins(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()

		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("demo.container", "[Container]\nImage=demo\n")
	write("demo.container.d/b.conf", "[Container]\nMemory=1g\n")
	write("demo.container.d/a.conf", "[Service]\nRestart=always\n")
	write("demo.container.d/notes.txt", "not a drop-in")
	write("demo.container.d/dir.conf/x", "a directory")
	write("container.d/shared.conf", "[Container]\nPull=newer\n")
	write("demo.volume", "[Volume]\n")

	app := Resolved{Quadlets: []podman.Quadlet{
		{Name: "demo.container", UnitName: "demo.service", Path: filepath.Join(dir, "demo.container")},
		{Name: "demo.volume", UnitName: "demo-volume.service", Path: filepath.Join(dir, "demo.volume")},
	}}

	files, err := app.Files(nil)
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, file := range files {
		names = append(names, file.Name)
	}

	if got := strings.Join(names, " "); got != "demo.container demo.container.d/a.conf demo.container.d/b.conf demo.volume" {
		t.Errorf("got %s", got)
	}

	if files[1].Path != filepath.Join(dir, "demo.container.d", "a.conf") || files[1].Content != "[Service]\nRestart=always\n" {
		t.Errorf("got %+v", files[1])
	}

	// A Quadlet's effective directives have every drop-in Quadlet reads,
	// the shared ones too, and a drop-in has none...
	if got := fmt.Sprint(files[0].Effective); got != "map[Container:map[Image:[demo] Memory:[1g] Pull:[newer]] Service:map[Restart:[always]]]" {
		t.Errorf("got %s", got)
	}

	if files[1].Effective != nil {
		t.Errorf("a drop-in has %v", files[1].Effective)
	}
}

func TestFilesGivesEachQuadletTheUnitItGenerates(t *testing.T) {
	dir := t.TempDir()

	write := func(name, content string) {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// podman quadlet list reads ServiceName= from the file alone, and
	// Quadlet from its drop-ins too...
	write("web.container", "[Container]\nImage=web\n")
	write("web.container.d/name.conf", "[Container]\nServiceName=site\n")
	write("demo.pod", "[Pod]\n")
	write("worker@.container", "[Container]\nImage=worker\n")
	write("broken.container", "[Container]\nImage=broken\n")

	app := Resolved{Quadlets: []podman.Quadlet{
		{Name: "web.container", UnitName: "web.service", Path: filepath.Join(dir, "web.container")},
		{Name: "demo.pod", UnitName: "demo-pod.service", Path: filepath.Join(dir, "demo.pod")},
		{Name: "worker@.container", UnitName: "worker@.service", Path: filepath.Join(dir, "worker@.container")},
		{Name: "broken.container", Path: filepath.Join(dir, "broken.container")},
	}}

	files, err := app.Files(nil)
	if err != nil {
		t.Fatal(err)
	}

	units := map[string]any{}
	for _, file := range files {
		units[file.Name] = nil
		if file.Unit != nil {
			units[file.Name] = *file.Unit
		}
	}

	want := map[string]any{
		"web.container":             "site.service",
		"web.container.d/name.conf": nil,
		"demo.pod":                  "demo-pod.service",
		"worker@.container":         "worker@.service",
		"broken.container":          nil,
	}

	for name, unit := range want {
		if got, ok := units[name]; !ok || got != unit {
			t.Errorf("%s: got %v, want %v", name, got, unit)
		}
	}
}

func TestLogsReadsTheServicesAsUnits(t *testing.T) {
	var got []string

	reader := journal.Reader{User: true, Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		got = append([]string{name}, args...)

		return []byte(`{"__REALTIME_TIMESTAMP": "1795000000000000", "_SYSTEMD_USER_UNIT": "-x.service", "PRIORITY": "6", "MESSAGE": "hi"}` + "\n"), nil
	}}

	app := Resolved{Services: []string{"-x.service", "demo-pod.service"}}

	payload, err := app.Logs(context.Background(), reader, journal.Options{Lines: 100, Since: "-1h", Priority: -1})
	if err != nil {
		t.Fatal(err)
	}

	if want := "journalctl --user --unit=-x.service --unit=demo-pod.service --lines=100 --since=-1h --output=json --no-pager"; strings.Join(got, " ") != want {
		t.Errorf("ran %q, want %q", strings.Join(got, " "), want)
	}

	if len(payload.Entries) != 1 || payload.Entries[0].Message != "hi" {
		t.Errorf("got %+v", payload.Entries)
	}

	if _, err := app.Logs(context.Background(), reader, journal.Options{Lines: 100, Since: "--help", Priority: -1}); err == nil {
		t.Error("a --since that's an option was passed on")
	}
}
