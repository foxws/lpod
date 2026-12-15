package containers

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/journal"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/quadlet"
	"github.com/foxws/lpod/internal/systemd"
)

// fakeHost answers podman, systemctl and journalctl from host() and the
// outputs, by the command's first words, and records every call.
type fakeHost struct {
	outputs map[string]string
	calls   []string
}

func (f *fakeHost) run(_ context.Context, name string, args ...string) ([]byte, error) {
	call := strings.Join(append([]string{name}, args...), " ")
	f.calls = append(f.calls, call)

	for prefix, out := range f.outputs {
		if strings.HasPrefix(call, prefix) {
			return []byte(out), nil
		}
	}

	h := host()

	switch call {
	case "podman ps --all --pod --format json":
		return json.Marshal(h.Containers)
	case "podman quadlet list --format json":
		return json.Marshal(h.Quadlets)
	}

	return nil, errors.New("unexpected call: " + call)
}

func (f *fakeHost) sources() Sources {
	return Sources{
		Podman:  podman.Client{Binary: "podman", Run: f.run},
		Systemd: systemd.Client{Systemctl: []string{"systemctl", "--user"}, Run: f.run},
		Journal: journal.Reader{User: true, Run: f.run},
	}
}

func TestFind(t *testing.T) {
	f := &fakeHost{}

	for name, want := range map[string]string{"demo-app": "demo-app", "111111111111": "demo-app", "1111111111111111": "demo-app", "scratch": "scratch"} {
		found, err := find(context.Background(), f.sources().Podman, name)
		if err != nil || found.Summary.Name != want {
			t.Errorf("find(%q) = %q, %v, want %s", name, found.Summary.Name, err, want)
		}
	}

	for name, want := range map[string]string{
		"11111111":   "No container named 11111111.",
		"5555-infra": "No container named 5555-infra.",
		"ghost":      "No container named ghost.",
		"-rf":        "Invalid name: -rf.",
		"../demo":    "Invalid name: ../demo.",
	} {
		if _, err := find(context.Background(), f.sources().Podman, name); err == nil || err.Error() != want {
			t.Errorf("find(%q) = %v, want %s", name, err, want)
		}
	}
}

func TestFindByQuadlet(t *testing.T) {
	f := &fakeHost{}

	// glance's container is named systemd-glance, and found by its unit...
	for file, want := range map[string]string{"demo-app.container": "demo-app", "glance.container": "systemd-glance"} {
		found, err := findByQuadlet(context.Background(), f.sources().Podman, file)
		if err != nil || found.Summary.Name != want || found.Quadlet == nil || found.Quadlet.Name != file {
			t.Errorf("findByQuadlet(%q) = %q, %v, want %s", file, found.Summary.Name, err, want)
		}
	}

	for file, want := range map[string]string{
		"demo-app":          "Invalid Quadlet: demo-app. Name a container Quadlet, such as NAME.container.",
		"demo.volume":       "Invalid Quadlet: demo.volume. Name a container Quadlet, such as NAME.container.",
		"-x.container":      "Invalid Quadlet: -x.container. Name a container Quadlet, such as NAME.container.",
		"scratch.container": "No Quadlet named scratch.container is installed.",
	} {
		if _, err := findByQuadlet(context.Background(), f.sources().Podman, file); err == nil || err.Error() != want {
			t.Errorf("findByQuadlet(%q) = %v, want %s", file, err, want)
		}
	}
}

func TestFindByQuadletSaysWhenItHasNoContainer(t *testing.T) {
	f := &fakeHost{outputs: map[string]string{
		"podman quadlet list": `[{"Name": "worker.container", "UnitName": "worker.service"}, {"Name": "twice.container", "UnitName": "twice.service"}, {"Name": "twice.container", "UnitName": "twice.service"}, {"Name": "broken.container", "UnitName": ""}]`,
	}}

	for file, want := range map[string]string{
		"worker.container": "worker.container has no container, so start it first.",
		"twice.container":  "twice.container is installed more than once, so name its container instead.",
		"broken.container": "Podman can't read broken.container, so it runs no container.",
	} {
		if _, err := findByQuadlet(context.Background(), f.sources().Podman, file); err == nil || err.Error() != want {
			t.Errorf("findByQuadlet(%q) = %v, want %s", file, err, want)
		}
	}
}

func TestFindRefusesAnInvalidNameBeforePodmanRuns(t *testing.T) {
	f := &fakeHost{}
	_, _ = find(context.Background(), f.sources().Podman, "--all")

	if len(f.calls) != 0 {
		t.Errorf("ran %q", f.calls)
	}
}

func TestInspect(t *testing.T) {
	f := &fakeHost{outputs: map[string]string{
		"podman container inspect -- 1111111111111111":                                       `[{"Id": "1111111111111111", "Created": "2026-11-26T10:00:00.5Z", "RestartCount": 9}]`,
		"podman stats --no-stream --format {{json .}} -- demo-app":                           `{"Name": "demo-app", "CPU": 2.5, "MemUsage": 300}`,
		"systemctl --user show --property=Id,NRestarts --timestamp=unix -- demo-app.service": "Id=demo-app.service\nNRestarts=2\n",
	}}

	payload, err := Inspect(context.Background(), f.sources(), "demo-app")
	if err != nil {
		t.Fatal(err)
	}

	got := payload.Container
	if *got.CPU != 2.5 || *got.Memory != 300 || got.Restarts != 2 || got.CreatedAt.Format(contract.TimeLayout) != "2026-11-26T10:00:00+00:00" {
		t.Errorf("got %+v", got)
	}

	// The Quadlet's file isn't there, so it's read as empty...
	if *got.RestartPolicy != "no" {
		t.Errorf("got the restart policy %v, want no", *got.RestartPolicy)
	}

	if got.MemoryLimit != nil {
		t.Errorf("got the memory limit %d without a root to read it from", *got.MemoryLimit)
	}
}

func TestInspectReadsTheMemoryLimit(t *testing.T) {
	f := &fakeHost{outputs: map[string]string{
		"podman container inspect -- 1111111111111111":                                       `[{"Id": "1111111111111111", "HostConfig": {"Memory": 1073741824}}]`,
		"podman stats --no-stream --format {{json .}} -- demo-app":                           `{"Name": "demo-app", "MemUsage": 300, "MemLimit": 1073741824}`,
		"systemctl --user show --property=Id,NRestarts --timestamp=unix -- demo-app.service": "Id=demo-app.service\nNRestarts=0\n",
		"podman container inspect -- 3333333333333333":                                       `[{"Id": "3333333333333333", "HostConfig": {"Memory": 268435456}}]`,
	}}
	sources := f.sources()
	sources.Root = limits()

	// Its service's MemoryMax= is lower than its own Memory=...
	payload, err := Inspect(context.Background(), sources, "demo-app")
	if err != nil || payload.Container.MemoryLimit == nil || *payload.Container.MemoryLimit != 512<<20 {
		t.Errorf("got %+v, %v, want the service's 512 MiB", payload.Container.MemoryLimit, err)
	}

	// One that doesn't run has the limit Podman gave it...
	payload, err = Inspect(context.Background(), sources, "scratch")
	if err != nil || payload.Container.MemoryLimit == nil || *payload.Container.MemoryLimit != 256<<20 {
		t.Errorf("got %+v, %v, want its own 256 MiB", payload.Container.MemoryLimit, err)
	}
}

func TestInspectDoesntSampleAContainerThatDoesntRun(t *testing.T) {
	f := &fakeHost{outputs: map[string]string{
		"podman container inspect -- 3333333333333333": `[{"Id": "3333333333333333", "RestartCount": 1, "HostConfig": {"RestartPolicy": {"Name": "always"}}}]`,
	}}

	payload, err := Inspect(context.Background(), f.sources(), "scratch")
	if err != nil {
		t.Fatal(err)
	}

	if got := payload.Container; got.CPU != nil || got.Restarts != 1 || *got.RestartPolicy != "always" {
		t.Errorf("got %+v", got)
	}

	for _, call := range f.calls {
		if strings.Contains(call, "stats") || strings.HasPrefix(call, "systemctl") {
			t.Errorf("ran %s", call)
		}
	}
}

func TestDetailOfAQuadletContainer(t *testing.T) {
	var inspected podman.Inspected
	if err := json.Unmarshal([]byte(`{
		"Created": "0001-01-01T00:00:00Z",
		"ImageDigest": "sha256:abc",
		"Config": {"User": "1000", "Labels": {"io.containers.autoupdate": "registry"}, "Env": ["PATH=/bin", "SECRET_FROM_FILE=x"],
			"Healthcheck": {"Test": ["CMD-SHELL", "curl", "-f", "http://localhost/up"], "Interval": 90500000000}},
		"HostConfig": {"Memory": 1024},
		"State": {"Health": {"Log": [{"End": "2026-11-15T13:21:55.9+01:00"}, {"End": "2026-11-15T13:22:25.9+01:00"}]}},
		"Mounts": [{"Type": "volume", "Name": "data", "Source": "/v/data/_data", "Destination": "/data", "RW": true, "Options": ["rbind", "z"]}],
		"NetworkSettings": {"Networks": {"web": {"IPAddress": "10.0.0.2"}, "db": {"IPAddress": ""}}}
	}`), &inspected); err != nil {
		t.Fatal(err)
	}

	unit := quadlet.Parse(podman.Quadlet{Name: "demo-app.container"}, strings.Join([]string{
		"[Container]",
		`Environment=TZ=UTC "GREETING=hello world" HOST_VAR`,
		"Environment=TZ=Europe/Amsterdam",
		"Secret=demo-key,type=env,target=APP_KEY",
		"Secret=demo-cert",
		"[Service]",
		"Restart=always",
	}, "\n"))

	detail := Detail(contract.Container{Name: "demo-app"}, inspected, &unit, 3)
	out := encode(t, detail)

	for _, want := range []string{
		`"created_at":null`,
		`"memory_limit":1024`,
		`"restart_policy":"always"`,
		`"restarts":3`,
		`"user":"1000"`,
		`"auto_update":"registry"`,
		`"digest":"sha256:abc"`,
		`"health_check":{"command":"curl -f http://localhost/up","interval":"90s","last_check":"2026-11-15T12:22:25+00:00"}`,
		`"mounts":[{"type":"volume","source":"data","destination":"/data","mode":"rw,z"}]`,
		`"networks":[{"name":"db","ip":null},{"name":"web","ip":"10.0.0.2"}]`,
		`"secrets":[{"name":"demo-key","type":"env","target":"APP_KEY"},{"name":"demo-cert","type":"mount","target":"demo-cert"}]`,
		`"environment":[{"name":"TZ","value":"Europe/Amsterdam"},{"name":"GREETING","value":"hello world"}]`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("got %s\nwant it to have %s", out, want)
		}
	}
}

func TestDetailOfAContainerOutsideQuadlet(t *testing.T) {
	inspected := podman.Inspected{RestartCount: 4}
	inspected.Config.Env = []string{"PATH=/bin", "HOME=/root", "APP_ENV=production", "container=podman"}
	inspected.Config.Healthcheck = &podman.Healthcheck{Test: []string{"NONE"}}

	detail := Detail(contract.Container{Name: "scratch"}, inspected, nil, -1)

	if detail.Restarts != 4 || detail.RestartPolicy != nil || detail.HealthCheck != nil {
		t.Errorf("got %+v", detail)
	}

	if out := encode(t, detail.Environment); out != `[{"name":"APP_ENV","value":"production"}]` {
		t.Errorf("got the environment %s", out)
	}

	if out := encode(t, detail); !strings.Contains(out, `"mounts":[],"networks":[],"secrets":[]`) {
		t.Errorf("got %s, want empty lists", out)
	}
}

func TestDetailOfAKubeContainerShowsItsOwnEnvironment(t *testing.T) {
	inspected := podman.Inspected{}
	inspected.Config.Env = []string{"APP_ENV=production"}
	unit := quadlet.Parse(podman.Quadlet{Name: "demo.kube"}, "[Kube]\nYaml=demo.yaml\n")

	detail := Detail(contract.Container{}, inspected, &unit, 0)

	if len(detail.Environment) != 1 || detail.Environment[0].Name != "APP_ENV" || *detail.RestartPolicy != "no" {
		t.Errorf("got %+v", detail)
	}
}

func TestUsage(t *testing.T) {
	stat := podman.Stat{CPU: 6.21, MemUsage: 100, MemLimit: 200, BlockInput: 3, BlockOutput: 4, PIDs: 42,
		Network: map[string]podman.NetworkStat{"eth0": {RxBytes: 10, TxBytes: 1}, "eth1": {RxBytes: 5, TxBytes: 2}}}

	out := encode(t, Usage(stat, time.Date(2026, 11, 15, 12, 4, 30, 500, time.UTC)))
	want := `{"cpu":6.21,"memory":100,"memory_limit":200,"net_in":15,"net_out":3,"block_in":3,"block_out":4,"pids":42,"sampled_at":"2026-11-15T12:04:30+00:00"}`

	if out != want {
		t.Errorf("got  %s\nwant %s", out, want)
	}

	if out := encode(t, Usage(podman.Stat{}, time.Time{})); !strings.Contains(out, `"net_in":null,"net_out":null`) {
		t.Errorf("got %s, want no network without one", out)
	}
}

func TestStats(t *testing.T) {
	f := &fakeHost{outputs: map[string]string{
		"podman stats --no-stream --format {{json .}} -- demo-app": `{"Name": "demo-app", "CPU": 2.5}`,
	}}
	now := func() time.Time { return time.Unix(1795000000, 0) }

	payload, err := Stats(context.Background(), f.sources().Podman, nil, "111111111111", now)
	if err != nil || payload.Stats.CPU != 2.5 {
		t.Errorf("got %+v, %v", payload, err)
	}

	if _, err := Stats(context.Background(), f.sources().Podman, nil, "systemd-glance", now); err == nil || err.Error() != "systemd-glance isn't running, so it has no stats." {
		t.Errorf("got %v, want it refused", err)
	}
}

func TestStatsTakesTheLowerMemoryLimit(t *testing.T) {
	f := &fakeHost{outputs: map[string]string{
		"podman stats --no-stream --format {{json .}} -- demo-app": `{"Name": "demo-app", "MemLimit": 17179869184}`,
	}}
	now := func() time.Time { return time.Unix(1795000000, 0) }

	payload, err := Stats(context.Background(), f.sources().Podman, limits(), "demo-app", now)
	if err != nil || payload.Stats.MemoryLimit != 512<<20 {
		t.Errorf("got %+v, %v, want the service's 512 MiB", payload.Stats, err)
	}

	// Without a limit, it's the host's memory, as Podman reports it...
	root := limits()
	delete(root, "sys/fs/cgroup/user.slice/user-1000.slice/user@1000.service/app.slice/demo-app.service/memory.max")

	if payload, _ := Stats(context.Background(), f.sources().Podman, root, "demo-app", now); payload.Stats.MemoryLimit != 16<<30 {
		t.Errorf("got %d, want the host's memory", payload.Stats.MemoryLimit)
	}
}

func TestLogs(t *testing.T) {
	f := &fakeHost{outputs: map[string]string{
		"journalctl --user --unit=demo-app.service --lines=5 ":  `{"__REALTIME_TIMESTAMP": "1795000000000000", "_SYSTEMD_USER_UNIT": "demo-app.service", "MESSAGE": "Started"}`,
		"podman logs --timestamps --tail 5 -- 3333333333333333": "2026-11-18T12:06:40.1+01:00 Listening\n",
	}}

	payload, err := Logs(context.Background(), f.sources(), "demo-app", 5)
	if err != nil || len(payload.Entries) != 1 || payload.Entries[0].Unit != "demo-app" {
		t.Errorf("got %+v, %v", payload, err)
	}

	payload, err = Logs(context.Background(), f.sources(), "scratch", 5)
	if err != nil || len(payload.Entries) != 1 || payload.Entries[0].Unit != "scratch" || payload.Entries[0].Message != "Listening" {
		t.Errorf("got %+v, %v", payload, err)
	}

	if _, err := Logs(context.Background(), f.sources(), "demo-app", 0); err == nil {
		t.Error("took --lines 0")
	}
}

func TestPodmanLogs(t *testing.T) {
	out := []byte("2026-11-18T12:06:40.123456789+01:00 Listening on :80\r\n\n2026-11-18T11:06:41Z  indented\nno time here\n")
	got := encode(t, PodmanLogs(out, "scratch"))
	want := `[` +
		`{"time":"2026-11-18T11:06:40+00:00","unit":"scratch","priority":6,"message":"Listening on :80"},` +
		`{"time":"2026-11-18T11:06:41+00:00","unit":"scratch","priority":6,"message":" indented"},` +
		`{"time":null,"unit":"scratch","priority":6,"message":"no time here"}` +
		`]`

	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	if got := encode(t, PodmanLogs(nil, "scratch")); got != "[]" {
		t.Errorf("got %s, want an empty list", got)
	}
}
