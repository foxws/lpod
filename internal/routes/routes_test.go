package routes

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/ondemand"
)

func stored() []Stored {
	main := "main"

	return []Stored{
		{Role: "app", Host: "hello.home.arpa", Upstream: "systemd-hello:8000", Main: true},
		{Role: "ws", Host: "hello-ws.home.arpa", Upstream: "systemd-hello-reverb:6001", Via: &main},
		{Role: "mail", Host: "hello-mail.home.arpa", Upstream: "systemd-hello-mailpit:8025"},
	}
}

func targets(t *testing.T, settings *ondemand.Settings, routes []Stored) string {
	t.Helper()

	var found []string
	for _, route := range Build(routes, settings) {
		target := "null"
		if route.Target != nil {
			target = *route.Target
		}

		found = append(found, target)
	}

	return strings.Join(found, " ")
}

func TestBuildSendsTheMainRouteToTheSocketOfAnOnDemandApplication(t *testing.T) {
	loopback, everywhere, ipv6 := "127.0.0.1", "0.0.0.0", "::1"

	cases := []struct {
		settings *ondemand.Settings
		want     string
	}{
		{nil, "systemd-hello:8000 systemd-hello:8000 systemd-hello-mailpit:8025"},
		{&ondemand.Settings{Port: 8080}, "host.containers.internal:8080 host.containers.internal:8080 systemd-hello-mailpit:8025"},
		{&ondemand.Settings{Port: 8080, Listen: &everywhere}, "host.containers.internal:8080 host.containers.internal:8080 systemd-hello-mailpit:8025"},
		{&ondemand.Settings{Port: 8080, Listen: &loopback}, "systemd-hello:8000 systemd-hello:8000 systemd-hello-mailpit:8025"},
		{&ondemand.Settings{Port: 8080, Listen: &ipv6}, "systemd-hello:8000 systemd-hello:8000 systemd-hello-mailpit:8025"},
	}

	for _, c := range cases {
		if got := targets(t, c.settings, stored()); got != c.want {
			t.Errorf("%+v: got %s, want %s", c.settings, got, c.want)
		}
	}

	if got := targets(t, nil, stored()[1:]); got != "null systemd-hello-mailpit:8025" {
		t.Errorf("without a main route, got %s", got)
	}
}

func TestBuildWritesEveryKeyOfTheFixture(t *testing.T) {
	var out bytes.Buffer
	if err := json.NewEncoder(&out).Encode(Build(stored()[:2], nil)); err != nil {
		t.Fatal(err)
	}

	want := `[{"role":"app","host":"hello.home.arpa","upstream":"systemd-hello:8000","main":true,"via":null,"target":"systemd-hello:8000"},` +
		`{"role":"ws","host":"hello-ws.home.arpa","upstream":"systemd-hello-reverb:6001","main":false,"via":"main","target":"systemd-hello:8000"}]` + "\n"

	if out.String() != want {
		t.Errorf("got  %s\nwant %s", out.String(), want)
	}
}

func TestReadTakesEitherLayoutsSite(t *testing.T) {
	dir := t.TempDir()

	if routes, err := Read(dir, "hello"); err != nil || len(routes) != 0 {
		t.Errorf("without a site, got %v and %v", routes, err)
	}

	site := filepath.Join(dir, "hello.caddy")
	content := "# Written by lpod.\n# lpod-routes: [{\"role\":\"app\",\"host\":\"hello.home.arpa\",\"upstream\":\"systemd-hello:8000\",\"main\":true}]\n\n@hello host hello.home.arpa\n"

	if err := os.WriteFile(site, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	routes, err := Read(dir, "hello")
	if err != nil || len(routes) != 1 || routes[0].Host != "hello.home.arpa" || !routes[0].Main {
		t.Errorf("got %+v and %v", routes, err)
	}

	if err := os.WriteFile(site, []byte("# lpod-routes: [{\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := Read(dir, "hello"); err == nil || !strings.Contains(err.Error(), "hello.caddy") {
		t.Errorf("got %v, want an error that names the site", err)
	}
}
