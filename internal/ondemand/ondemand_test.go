package ondemand

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/systemd"
)

func TestReadIsNilWhenOnDemandIsOff(t *testing.T) {
	dir := t.TempDir()

	if settings, err := Read(dir, "hello"); settings != nil || err != nil {
		t.Errorf("without a socket, got %+v and %v", settings, err)
	}

	if err := os.WriteFile(SocketPath(dir, "hello"), []byte("[Socket]\nListenStream=8080\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if settings, err := Read(dir, "hello"); settings != nil || err != nil {
		t.Errorf("without settings, got %+v and %v", settings, err)
	}
}

func TestReadReadsTheSettingsOfTheSocket(t *testing.T) {
	dir := t.TempDir()
	content := "# Written by lpod.\n# lpod-ondemand: {\"port\":8080,\"local_port\":18080,\"app_port\":8000,\"listen\":\"127.0.0.1\",\"workers\":[]}\n[Socket]\n"

	if err := os.WriteFile(SocketPath(dir, "hello"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	settings, err := Read(dir, "hello")
	if err != nil || settings == nil || settings.Port != 8080 || settings.Listen == nil || *settings.Listen != "127.0.0.1" {
		t.Errorf("got %+v and %v", settings, err)
	}
}

func TestStatus(t *testing.T) {
	dir := t.TempDir()
	var calls []string

	client := systemd.Client{Systemctl: []string{"systemctl", "--user"}, Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(append([]string{name}, args...), " "))

		return []byte("Id=shop.service\nActiveState=inactive\n\nId=shop-ondemand.socket\nActiveState=active\n"), nil
	}}

	payload, err := Status(context.Background(), client, dir, "shop", "shop.service")
	if err != nil {
		t.Fatal(err)
	}

	out, _ := json.Marshal(payload)
	want := `{"contract":1,"ondemand":{"enabled":false,"listening":false,"awake":false,"port":null,"local_port":null,"app_port":null,"listen":null,"idle_timeout":null,"workers":[],"idle_check":null,"schedule":null}}`

	if string(out) != want {
		t.Errorf("got  %s\nwant %s", out, want)
	}

	content := "# lpod-ondemand: " + `{"port":8080,"local_port":18080,"app_port":8000,"listen":null,"idle_timeout":"15min","workers":["shop-queue"],` +
		`"idle_check":{"container":"shop-queue","user":null,"command":"php artisan app:idle"},"schedule":{"container":"shop-cron","at":["*:00"]}}` + "\n[Socket]\n"
	if err := os.WriteFile(SocketPath(dir, "shop"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	payload, err = Status(context.Background(), client, dir, "shop", "shop.service")
	if err != nil {
		t.Fatal(err)
	}

	out, _ = json.Marshal(payload)
	want = `{"contract":1,"ondemand":{"enabled":true,"listening":true,"awake":false,"port":8080,"local_port":18080,"app_port":8000,"listen":null,"idle_timeout":"15min","workers":["shop-queue"],` +
		`"idle_check":{"container":"shop-queue","user":null,"command":"php artisan app:idle"},"schedule":{"container":"shop-cron","at":["*:00"],"environment":{}}}}`

	if string(out) != want {
		t.Errorf("got  %s\nwant %s", out, want)
	}

	if calls[1] != "systemctl --user show --property=Id,ActiveState --timestamp=unix -- shop.service shop-ondemand.socket" {
		t.Errorf("ran %q", calls)
	}
}

func TestRemove(t *testing.T) {
	dir, quadlets := t.TempDir(), t.TempDir()
	main := filepath.Join(quadlets, "demo-app.container")

	files := map[string]string{
		filepath.Join(dir, "demo-ondemand.socket"):                "# lpod-ondemand: {\"port\": 8000, \"schedule\": {\"container\": \"demo-schedule\", \"at\": [\"01:00\"]}}\n",
		filepath.Join(dir, "demo-ondemand.service"):               "[Unit]\n",
		filepath.Join(dir, "demo-idle.timer"):                     "[Unit]\n",
		filepath.Join(dir, "demo-schedule.timer"):                 "[Unit]\n",
		filepath.Join(dir, "other.timer"):                         "[Unit]\n",
		main + ".d/lpod-ondemand.conf":                            "[Unit]\n",
		filepath.Join(quadlets, "demo-x.container.d/memory.conf"): "[Container]\n",
	}

	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var calls []string

	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(append([]string{name}, args...), " "))

		return nil, nil
	}

	removed, err := Remove(context.Background(), systemd.New(false, run), dir, "demo", "demo-app.service", []string{main, filepath.Join(quadlets, "demo-x.container")})
	if err != nil || !removed {
		t.Fatalf("Remove() = %v, %v", removed, err)
	}

	for _, gone := range []string{"demo-ondemand.socket", "demo-ondemand.service", "demo-idle.timer", "demo-schedule.timer"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); !os.IsNotExist(err) {
			t.Errorf("%s is still there", gone)
		}
	}

	for _, kept := range []string{filepath.Join(dir, "other.timer"), filepath.Join(quadlets, "demo-x.container.d/memory.conf")} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("%s was removed", kept)
		}
	}

	if _, err := os.Stat(main + ".d"); !os.IsNotExist(err) {
		t.Error("the main unit's drop-in folder is still there")
	}

	if last := calls[len(calls)-1]; !strings.HasSuffix(last, "--no-block start -- demo-app.service") {
		t.Errorf("the last call = %q, want the main unit started", last)
	}

	if removed, err := Remove(context.Background(), systemd.New(false, run), dir, "demo", "demo-app.service", nil); removed || err != nil {
		t.Errorf("Remove() without on-demand = %v, %v", removed, err)
	}
}
