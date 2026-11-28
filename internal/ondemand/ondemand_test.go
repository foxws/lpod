package ondemand

import (
	"context"
	"encoding/json"
	"os"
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
