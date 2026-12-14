package pods

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/containers"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/quadlet"
	"github.com/foxws/lpod/internal/systemd"
)

// encode writes v as JSON on one line, without escaping ">" as
// contract.Write doesn't.
func encode(t *testing.T, v any) string {
	t.Helper()

	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)

	if err := encoder.Encode(v); err != nil {
		t.Fatal(err)
	}

	return strings.TrimSuffix(out.String(), "\n")
}

// host has a .pod of demo, a pod of a .kube, and a pod Quadlet doesn't run.
func host() Host {
	unit := func(name string) map[string]string { return map[string]string{"PODMAN_SYSTEMD_UNIT": name} }

	return Host{
		Pods: []podman.Pod{
			{ID: "5555555555555555", Name: "scratch-pod", Status: "Degraded", Created: "2026-11-17T10:00:00.123456789Z", Networks: []string{"podman"}},
			{ID: "aaaaaaaaaaaaaaaa", Name: "demo", Status: "Running", Created: "2026-11-17T11:00:00+01:00", Networks: []string{"demo"}},
			{ID: "kkkkkkkkkkkkkkkk", Name: "paperless", Status: "Running"},
		},
		Containers: []podman.Container{
			{ID: "1", Pod: "5555555555555555", State: "exited"},
			{ID: "2", Pod: "5555555555555555", IsInfra: true, Ports: []podman.Port{{HostIP: "127.0.0.1", HostPort: 9000, ContainerPort: 80, Protocol: "tcp"}}},
			{ID: "3", Pod: "aaaaaaaaaaaaaaaa", IsInfra: true, Labels: unit("demo-pod.service")},
			{ID: "4", Pod: "aaaaaaaaaaaaaaaa", State: "running", Labels: unit("demo-app.service")},
			{ID: "5", Pod: "kkkkkkkkkkkkkkkk", State: "running", Labels: unit("paperless.service")},
			{ID: "6", Pod: "kkkkkkkkkkkkkkkk", State: "exited", Labels: unit("paperless.service")},
			{ID: "7", State: "running"},
		},
		Quadlets: []podman.Quadlet{
			{Name: "demo.pod", UnitName: "demo-pod.service", App: "demo"},
			{Name: "demo-app.container", UnitName: "demo-app.service", App: "demo"},
			{Name: "paperless.kube", UnitName: "paperless.service"},
		},
	}
}

func TestBuild(t *testing.T) {
	want := `[` +
		`{"id":"aaaaaaaaaaaa","name":"demo","status":"running","application":"demo","quadlet":"demo.pod","unit":"demo-pod.service","containers":1,"running":1,"ports":[],"networks":["demo"],"created_at":"2026-11-17T10:00:00+00:00"},` +
		`{"id":"kkkkkkkkkkkk","name":"paperless","status":"running","application":"paperless","quadlet":"paperless.kube","unit":"paperless.service","containers":2,"running":1,"ports":[],"networks":[],"created_at":null},` +
		`{"id":"555555555555","name":"scratch-pod","status":"degraded","application":null,"quadlet":null,"unit":null,"containers":1,"running":0,"ports":["127.0.0.1:9000->80/tcp"],"networks":["podman"],"created_at":"2026-11-17T10:00:00+00:00"}` +
		`]`

	if got := encode(t, Build(host())); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestAPodWithoutItsQuadletHasTheApplicationOfAContainer(t *testing.T) {
	h := host()
	h.Quadlets = h.Quadlets[1:]

	got := Build(h)[0]

	if got.Name != "demo" || got.Application == nil || *got.Application != "demo" || got.Quadlet != nil || got.Unit != nil {
		t.Errorf("got %+v, want demo's application without a Quadlet", got)
	}
}

func TestBuildWithoutPods(t *testing.T) {
	if got := encode(t, Build(Host{})); got != "[]" {
		t.Errorf("got %s, want an empty list", got)
	}
}

func TestListStopsWhenPodmanFails(t *testing.T) {
	failure := errors.New("podman pod: Error: database is locked")
	client := podman.Client{Binary: "podman", Run: func(context.Context, string, ...string) ([]byte, error) { return nil, failure }}

	if _, err := List(context.Background(), client, nil); !errors.Is(err, failure) {
		t.Errorf("got %v, want %v", err, failure)
	}
}

// stopped writes the Quadlets of demo, whose pod stopped, and of media,
// whose pod failed, to a temporary directory, and returns them as "podman
// quadlet list" lists them, with the directory. demo's pod is named in a
// drop-in, and media's isn't named.
func stopped(t *testing.T) ([]podman.Quadlet, string) {
	t.Helper()

	dir := t.TempDir()
	files := map[string]string{
		"demo/demo.pod":                  "[Pod]\nNetwork=demo.network:ip=10.89.0.9\nNetwork=host\n",
		"demo/demo.pod.d/lpod-name.conf": "[Pod]\nPodName=demo\n",
		"demo/demo.network":              "[Network]\nNetworkName=demo\n",
		"demo/demo-app.container":        "[Container]\nImage=ghcr.io/example/demo:4\nPod=demo.pod\n",
		"demo/demo-db.container":         "[Container]\nImage=docker.io/library/postgres:18\nPod=demo.pod\n",
		"media/media.pod":                "[Pod]\nNetwork=media.network\n",
		"media/media-app.container":      "[Container]\nImage=docker.io/jellyfin/jellyfin:10.11\nPod=media.pod\n",
	}

	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	quadlet := func(app, name, unit string) podman.Quadlet {
		return podman.Quadlet{Name: name, UnitName: unit, Path: filepath.Join(dir, app, name), App: app}
	}

	return []podman.Quadlet{
		quadlet("demo", "demo.pod", "demo-pod.service"),
		quadlet("demo", "demo.network", "demo-network.service"),
		quadlet("demo", "demo-app.container", "demo-app.service"),
		quadlet("demo", "demo-db.container", "demo-db.service"),
		quadlet("media", "media.pod", "media-pod.service"),
		quadlet("media", "media-app.container", "media-app.service"),
	}, dir
}

func TestBuildAddsThePodsOfStoppedUnits(t *testing.T) {
	quadlets, dir := stopped(t)
	h := host()
	h.Quadlets = quadlets
	h.Units = quadlet.Load(quadlets, []string{dir})
	h.States = []systemd.Unit{{"Id": "media-pod.service", "ActiveState": "failed"}}

	// demo's pod runs in host(), so only media gets a row...
	want := `[` +
		`{"id":"aaaaaaaaaaaa","name":"demo","status":"running","application":"demo","quadlet":"demo.pod","unit":"demo-pod.service","containers":1,"running":1,"ports":[],"networks":["demo"],"created_at":"2026-11-17T10:00:00+00:00"},` +
		`{"id":null,"name":"systemd-media","status":"failed","application":"media","quadlet":"media.pod","unit":"media-pod.service","containers":1,"running":0,"ports":[],"networks":["systemd-media"],"created_at":null},`

	if got := encode(t, Build(h)); !strings.HasPrefix(got, want) {
		t.Errorf("got  %s\nwant %s…", got, want)
	}
}

func TestBuildAddsAStoppedPodNamedInADropin(t *testing.T) {
	quadlets, dir := stopped(t)
	h := Host{
		Quadlets: quadlets,
		Units:    quadlet.Load(quadlets, []string{dir}),
		States:   []systemd.Unit{{"Id": "demo-pod.service", "ActiveState": "inactive"}, {"Id": "media-pod.service", "ActiveState": "inactive"}},
	}

	want := `{"id":null,"name":"demo","status":"inactive","application":"demo","quadlet":"demo.pod","unit":"demo-pod.service","containers":2,"running":0,"ports":[],"networks":["demo","host"],"created_at":null}`

	if got := encode(t, Build(h)[0]); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestAPodThatIsThereByNameGetsNoOtherRow(t *testing.T) {
	quadlets, dir := stopped(t)
	h := Host{
		Pods:     []podman.Pod{{ID: "mmmmmmmmmmmmmmmm", Name: "systemd-media", Status: "Exited"}},
		Quadlets: quadlets,
		Units:    quadlet.Load(quadlets, []string{dir}),
	}

	got := Build(h)
	if len(got) != 2 || got[0].Name != "demo" || got[0].Status != "unknown" || got[1].ID == nil || got[1].Status != "exited" {
		t.Errorf("got %+v, want demo's unit and Podman's media", got)
	}
}

func TestListShowsTheStoppedUnitsWithOneSystemctlCall(t *testing.T) {
	quadlets, dir := stopped(t)
	listed, err := json.Marshal(quadlets)
	if err != nil {
		t.Fatal(err)
	}

	client := podman.Client{Binary: "podman", Run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if args[0] == "quadlet" {
			return listed, nil
		}

		return []byte(`[]`), nil
	}}

	var calls []string
	units := &containers.Units{Dirs: []string{dir}, Systemd: systemd.New(false, func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(append([]string{name}, args...), " "))

		return []byte("Id=demo-pod.service\nActiveState=inactive\n\nId=media-pod.service\nActiveState=activating\n"), nil
	})}

	payload, err := List(context.Background(), client, units)
	if err != nil {
		t.Fatal(err)
	}

	want := "systemctl --user show --property=Id,ActiveState --timestamp=unix -- demo-pod.service media-pod.service"
	if strings.Join(calls, "\n") != want {
		t.Errorf("got %q, want %q", calls, want)
	}

	if len(payload.Pods) != 2 || payload.Pods[0].Status != "inactive" || payload.Pods[1].Status != "activating" {
		t.Errorf("got %+v", payload.Pods)
	}
}
