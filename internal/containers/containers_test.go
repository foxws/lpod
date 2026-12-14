package containers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/quadlet"
	"github.com/foxws/lpod/internal/systemd"
)

// limits is a host with 16 GiB of memory, where demo-app's process (42)
// runs under demo-app.service, which has MemoryMax=512M.
func limits() fstest.MapFS {
	service := "sys/fs/cgroup/user.slice/user-1000.slice/user@1000.service/app.slice/demo-app.service"

	return fstest.MapFS{
		"proc/meminfo":   {Data: []byte("MemTotal:       16777216 kB\n")},
		"proc/42/cgroup": {Data: []byte("0::/user.slice/user-1000.slice/user@1000.service/app.slice/demo-app.service/libpod-payload-1111\n")},
		service + "/libpod-payload-1111/memory.max": {Data: []byte("max\n")},
		service + "/memory.max":                     {Data: []byte("536870912\n")},
	}
}

func host() Host {
	return Host{
		Containers: []podman.Container{
			{ID: "3333333333333333", Names: []string{"scratch"}, Image: "docker.io/library/alpine:3", State: "exited", ExitCode: 0, Status: "Exited (0) 1 day ago", PodName: "scratch-pod"},
			{ID: "1111111111111111", Names: []string{"demo-app"}, Image: "ghcr.io/example/demo:4", State: "running", Status: "Up 2 hours (healthy)", StartedAt: 1795000000, Pid: 42,
				Labels: map[string]string{"PODMAN_SYSTEMD_UNIT": "demo-app.service"},
				Ports:  []podman.Port{{HostPort: 8000, ContainerPort: 8080, Protocol: "tcp", Range: 1}}},
			{ID: "2222222222222222", Names: []string{"systemd-glance"}, Image: "docker.io/glanceapp/glance:latest", State: "exited", ExitCode: 1, StartedAt: 1795000000,
				Labels: map[string]string{"PODMAN_SYSTEMD_UNIT": "glance.service"}},
			{ID: "5555555555555555", Names: []string{"5555-infra"}, IsInfra: true, State: "running"},
		},
		Quadlets: []podman.Quadlet{
			{Name: "demo-app.container", UnitName: "demo-app.service", App: "demo"},
			{Name: "glance.container", UnitName: "glance.service"},
		},
		Stats: []podman.Stat{{Name: "demo-app", CPU: 2.5, MemUsage: 300000000}, {Name: "systemd-glance", CPU: 9, MemUsage: 9}},
	}
}

func TestBuild(t *testing.T) {
	out := encode(t, Build(host()))

	want := `[` +
		`{"id":"111111111111","name":"demo-app","image":"ghcr.io/example/demo:4","state":"running","health":"healthy","exit_code":null,"application":"demo","quadlet":"demo-app.container","unit":"demo-app.service","pod":null,"ports":["0.0.0.0:8000->8080/tcp"],"cpu":2.5,"memory":300000000,"memory_limit":null,"started_at":"2026-11-18T11:06:40+00:00"},` +
		`{"id":"222222222222","name":"systemd-glance","image":"docker.io/glanceapp/glance:latest","state":"exited","health":null,"exit_code":1,"application":"glance","quadlet":"glance.container","unit":"glance.service","pod":null,"ports":[],"cpu":null,"memory":null,"memory_limit":null,"started_at":null},` +
		`{"id":"333333333333","name":"scratch","image":"docker.io/library/alpine:3","state":"exited","health":null,"exit_code":0,"application":null,"quadlet":null,"unit":null,"pod":"scratch-pod","ports":[],"cpu":null,"memory":null,"memory_limit":null,"started_at":null}` +
		`]`

	if out != want {
		t.Errorf("got  %s\nwant %s", out, want)
	}
}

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

func TestBuildReadsMemoryLimits(t *testing.T) {
	h := host()
	h.Root = limits()

	// Podman reports the host's memory for a container without a limit of
	// its own, and doesn't see its service's...
	h.Stats[0].MemLimit = 16 << 30

	for _, container := range Build(h) {
		switch {
		case container.Name == "demo-app" && (container.MemoryLimit == nil || *container.MemoryLimit != 512<<20):
			t.Errorf("demo-app: got the memory limit %v, want its service's 512 MiB", container.MemoryLimit)
		case container.Name != "demo-app" && container.MemoryLimit != nil:
			t.Errorf("%s: got the memory limit %d of a container that doesn't run", container.Name, *container.MemoryLimit)
		}
	}

	// Without MemoryMax= on the service, it has no limit...
	delete(h.Root.(fstest.MapFS), "sys/fs/cgroup/user.slice/user-1000.slice/user@1000.service/app.slice/demo-app.service/memory.max")

	if got := Build(h)[0]; got.MemoryLimit != nil {
		t.Errorf("got the memory limit %d, want none", *got.MemoryLimit)
	}
}

func TestBuildWithoutStats(t *testing.T) {
	h := host()
	h.Stats = nil

	for _, container := range Build(h) {
		if container.CPU != nil || container.Memory != nil {
			t.Errorf("%s: got CPU or memory without stats", container.Name)
		}
	}
}

func TestAContainerOfAUnitWithoutAQuadletHasNoApplication(t *testing.T) {
	h := host()
	h.Quadlets = nil

	if got := Build(h)[0]; got.Application != nil || got.Unit != nil {
		t.Errorf("got %+v, want no application", got)
	}
}

func TestHealth(t *testing.T) {
	for status, want := range map[string]string{"Up 2 hours (healthy)": "healthy", "Up 1 second (starting)": "starting", "Up 2 hours (unhealthy)": "unhealthy"} {
		if got := Health(status); got == nil || *got != want {
			t.Errorf("Health(%q) = %v, want %s", status, got, want)
		}
	}

	if Health("Up 2 hours") != nil {
		t.Error("found a health without a check")
	}
}

func TestListShowsContainersWithoutStats(t *testing.T) {
	var calls []string
	var mu sync.Mutex
	client := podman.Client{Binary: "podman", Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		mu.Lock()
		calls = append(calls, strings.Join(append([]string{name}, args...), " "))
		mu.Unlock()

		if args[0] == "stats" {
			return nil, errors.New("podman stats: Error: cgroups v1 isn't supported")
		}

		return []byte(`[]`), nil
	}}

	payload, err := List(context.Background(), client, fstest.MapFS{}, nil)
	if err != nil || payload.Contract != 1 || len(calls) != 3 {
		t.Errorf("got %+v and %v after %q", payload, err, calls)
	}
}

func TestListRunsPodmansCommandsAtTheSameTime(t *testing.T) {
	var started sync.WaitGroup
	started.Add(3)

	// Each command waits for the other two to start, which only happens
	// when they run at the same time...
	all := make(chan struct{})
	go func() {
		started.Wait()
		close(all)
	}()

	client := podman.Client{Binary: "podman", Run: func(context.Context, string, ...string) ([]byte, error) {
		started.Done()

		select {
		case <-all:
			return []byte(`[]`), nil
		case <-time.After(5 * time.Second):
			return nil, errors.New("the commands ran one after another")
		}
	}}

	if _, err := List(context.Background(), client, nil, nil); err != nil {
		t.Error(err)
	}
}

func TestListStopsWhenPsFails(t *testing.T) {
	failure := errors.New("podman ps: Error: database is locked")
	client := podman.Client{Binary: "podman", Run: func(context.Context, string, ...string) ([]byte, error) { return nil, failure }}

	if _, err := List(context.Background(), client, fstest.MapFS{}, nil); !errors.Is(err, failure) {
		t.Errorf("got %v, want %v", err, failure)
	}
}

// stopped writes demo's Quadlets to a temporary directory, as "podman
// quadlet install" puts them, and returns them as "podman quadlet list"
// lists them, with the directory. demo-app runs, demo-db and its pod
// demo stopped, glance failed, and whoami's unit systemd doesn't know.
// The names of demo-db and its pod are set in drop-ins.
func stopped(t *testing.T) ([]podman.Quadlet, string) {
	t.Helper()

	dir := t.TempDir()
	files := map[string]string{
		"demo/demo-app.container":                 "[Container]\nImage=ghcr.io/example/demo:4\nContainerName=demo-app\nPublishPort=8000:8080\n",
		"demo/demo-db.container":                  "[Container]\nImage=demo-db.build\nPod=demo.pod\n",
		"demo/demo-db.container.d/lpod-name.conf": "[Container]\nContainerName=demo-db\n",
		"demo/demo-db.build":                      "[Build]\nImageTag=localhost/demo-db:latest\n",
		"demo/demo.pod":                           "[Pod]\nNetwork=demo.network\n",
		"demo/demo.pod.d/name.conf":               "[Pod]\nPodName=demo\n",
		"demo/demo.network":                       "[Network]\nNetworkName=demo\n",
		"glance/glance.container":                 "[Container]\nImage=docker.io/glanceapp/glance:latest\n",
		"whoami.container":                        "[Container]\nImage=docker.io/traefik/whoami:latest\n",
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

	return []podman.Quadlet{
		{Name: "demo-app.container", UnitName: "demo-app.service", Path: filepath.Join(dir, "demo/demo-app.container"), App: "demo"},
		{Name: "demo-db.container", UnitName: "demo-db.service", Path: filepath.Join(dir, "demo/demo-db.container"), App: "demo"},
		{Name: "demo-db.build", UnitName: "demo-db-build.service", Path: filepath.Join(dir, "demo/demo-db.build"), App: "demo"},
		{Name: "demo.pod", UnitName: "demo-pod.service", Path: filepath.Join(dir, "demo/demo.pod"), App: "demo"},
		{Name: "demo.network", UnitName: "demo-network.service", Path: filepath.Join(dir, "demo/demo.network"), App: "demo"},
		{Name: "glance.container", UnitName: "glance.service", Path: filepath.Join(dir, "glance/glance.container")},
		{Name: "whoami.container", UnitName: "whoami.service", Path: filepath.Join(dir, "whoami.container")},
	}, dir
}

func TestBuildAddsTheContainersOfStoppedUnits(t *testing.T) {
	quadlets, dir := stopped(t)
	h := Host{
		Containers: []podman.Container{
			{ID: "1111111111111111", Names: []string{"demo-app"}, Image: "ghcr.io/example/demo:4", State: "running",
				Labels: map[string]string{"PODMAN_SYSTEMD_UNIT": "demo-app.service"}},
		},
		Quadlets: quadlets,
		Units:    quadlet.Load(quadlets, []string{dir}),
		States: []systemd.Unit{
			{"Id": "demo-db.service", "ActiveState": "inactive"},
			{"Id": "glance.service", "ActiveState": "failed"},
		},
	}

	want := `[` +
		`{"id":"111111111111","name":"demo-app","image":"ghcr.io/example/demo:4","state":"running","health":null,"exit_code":null,"application":"demo","quadlet":"demo-app.container","unit":"demo-app.service","pod":null,"ports":[],"cpu":null,"memory":null,"memory_limit":null,"started_at":null},` +
		`{"id":null,"name":"demo-db","image":"localhost/demo-db:latest","state":"inactive","health":null,"exit_code":null,"application":"demo","quadlet":"demo-db.container","unit":"demo-db.service","pod":"demo","ports":[],"cpu":null,"memory":null,"memory_limit":null,"started_at":null},` +
		`{"id":null,"name":"systemd-glance","image":"docker.io/glanceapp/glance:latest","state":"failed","health":null,"exit_code":null,"application":"glance","quadlet":"glance.container","unit":"glance.service","pod":null,"ports":[],"cpu":null,"memory":null,"memory_limit":null,"started_at":null},` +
		`{"id":null,"name":"systemd-whoami","image":"docker.io/traefik/whoami:latest","state":"unknown","health":null,"exit_code":null,"application":"whoami","quadlet":"whoami.container","unit":"whoami.service","pod":null,"ports":[],"cpu":null,"memory":null,"memory_limit":null,"started_at":null}` +
		`]`

	if got := encode(t, Build(h)); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestAUnitWhoseContainerIsThereGetsNoOtherRow(t *testing.T) {
	quadlets, dir := stopped(t)

	// glance's container stops, and is still there, and whoami's has the
	// name whoami's unit would give it without its label...
	h := Host{
		Containers: []podman.Container{
			{ID: "2222222222222222", Names: []string{"systemd-glance"}, State: "stopping", Labels: map[string]string{"PODMAN_SYSTEMD_UNIT": "glance.service"}},
			{ID: "3333333333333333", Names: []string{"systemd-whoami"}, State: "running"},
		},
		Quadlets: quadlets,
		Units:    quadlet.Load(quadlets, []string{dir}),
	}

	var names []string
	for _, container := range Build(h) {
		names = append(names, container.Name)
	}

	if strings.Join(names, " ") != "demo-app demo-db systemd-glance systemd-whoami" {
		t.Errorf("got %q, want one row for each container", names)
	}

	if got := Build(h)[2]; got.ID == nil || got.State != "stopping" {
		t.Errorf("got %+v, want Podman's row of glance", got)
	}
}

func TestListShowsTheStoppedUnitsWithOneSystemctlCall(t *testing.T) {
	quadlets, dir := stopped(t)
	listed, err := json.Marshal(quadlets)
	if err != nil {
		t.Fatal(err)
	}

	client := podman.Client{Binary: "podman", Run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch args[0] {
		case "quadlet":
			return listed, nil
		case "ps":
			return []byte(`[{"Id": "1111111111111111", "Names": ["demo-app"], "State": "running", "Labels": {"PODMAN_SYSTEMD_UNIT": "demo-app.service"}}]`), nil
		}

		return []byte(`[]`), nil
	}}

	var calls []string
	units := &Units{Dirs: []string{dir}, Systemd: systemd.New(true, func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(append([]string{name}, args...), " "))

		return []byte("Id=demo-db.service\nActiveState=inactive\n\nId=glance.service\nActiveState=failed\n"), nil
	})}

	payload, err := List(context.Background(), client, nil, units)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"systemctl show --property=Id,ActiveState --timestamp=unix -- demo-db.service glance.service whoami.service"}
	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("got %q, want %q", calls, want)
	}

	if len(payload.Containers) != 4 || payload.Containers[2].State != "failed" || payload.Containers[3].State != "unknown" {
		t.Errorf("got %+v", payload.Containers)
	}
}

func TestListWithoutUnitsDoesntAskSystemd(t *testing.T) {
	quadlets, _ := stopped(t)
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

	payload, err := List(context.Background(), client, nil, nil)
	if err != nil || len(payload.Containers) != 0 {
		t.Errorf("got %+v and %v, want only Podman's containers", payload.Containers, err)
	}
}
