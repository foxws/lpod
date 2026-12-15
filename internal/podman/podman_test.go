package podman

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

// answer returns a Run that prints out for the podman command want, and
// fails for any other.
func answer(want, out string) func(context.Context, string, ...string) ([]byte, error) {
	return func(_ context.Context, name string, args ...string) ([]byte, error) {
		if call := strings.Join(append([]string{name}, args...), " "); call != want {
			return nil, errors.New("unexpected call: " + call)
		}

		return []byte(out), nil
	}
}

func TestNewRunsThePodmanTheEnvironmentNames(t *testing.T) {
	getenv := func(name string) string {
		if name == "LPOD_PODMAN_BINARY" {
			return "/opt/podman"
		}

		return ""
	}

	if got := New(getenv, nil).Binary; got != "/opt/podman" {
		t.Errorf("got %s, want /opt/podman", got)
	}

	if got := New(func(string) string { return "" }, nil).Binary; got != "podman" {
		t.Errorf("got %s, want podman", got)
	}
}

func TestInfo(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman info --format json",
		`{"host": {"networkBackend": "netavark"}, "store": {"graphRoot": "/srv/storage", "graphDriverName": "overlay"}}`)}

	info, err := client.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if info.Host.NetworkBackend != "netavark" || info.Store.GraphRoot != "/srv/storage" || info.Store.GraphDriverName != "overlay" {
		t.Errorf("got %+v", info)
	}
}

func TestContainers(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman ps --all --pod --format json",
		`[{"Id": "abc", "Names": ["demo-app"], "State": "running", "Pod": "def", "PodName": "demo"}]`)}

	containers, err := client.Containers(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if len(containers) != 1 || containers[0].Names[0] != "demo-app" || containers[0].State != "running" || containers[0].PodName != "demo" {
		t.Errorf("got %+v", containers)
	}
}

func TestContainersReadsNullAsNone(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman ps --all --pod --format json", "null\n")}

	containers, err := client.Containers(context.Background())
	if err != nil || len(containers) != 0 {
		t.Errorf("got %+v and %v, want none", containers, err)
	}
}

func TestQuadlets(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman quadlet list --format json", `[
		{"Name": "demo-app.container", "UnitName": "demo-app.service", "App": "demo"},
		{"Name": "glance.container", "UnitName": "glance.service", "App": ""},
		{"Name": "demo-data.volume", "UnitName": "demo-data-volume.service", "App": "demo"}
	]`)}

	quadlets, err := client.Quadlets(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	type summary struct {
		base, ext, app string
		service        bool
	}

	want := []summary{
		{"demo-app", "container", "demo", true},
		{"glance", "container", "glance", true},
		{"demo-data", "volume", "demo", false},
	}

	for i, q := range quadlets {
		if got := (summary{q.Base(), q.Ext(), q.Application(), q.RunsAService()}); got != want[i] {
			t.Errorf("%s: got %+v, want %+v", q.Name, got, want[i])
		}
	}
}

func TestQuadletsTakeTheirUnitFromUnitName(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman quadlet list --format json", `[
		{"Name": "demo-app.container", "UnitName": "demo-app.service", "App": "demo"}
	]`)}

	client.UnitName = func(q Quadlet) string { return "site.service" }

	quadlets, err := client.Quadlets(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if len(quadlets) != 1 || quadlets[0].UnitName != "site.service" {
		t.Errorf("got %+v, want site.service", quadlets)
	}
}

func TestAFailedCommandIsAnError(t *testing.T) {
	failure := errors.New("podman quadlet: Error: no such command")
	client := Client{Binary: "podman", Run: func(context.Context, string, ...string) ([]byte, error) { return nil, failure }}

	if _, err := client.Quadlets(context.Background()); !errors.Is(err, failure) {
		t.Errorf("got %v, want %v", err, failure)
	}
}

func TestOutputThatIsntJSONIsAnError(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman info --format json", "Error\n")}

	if _, err := client.Info(context.Background()); err == nil || !strings.Contains(err.Error(), "podman info") {
		t.Errorf("got %v, want an error about podman info", err)
	}
}

func TestContainersReadsTheImageAndLabels(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman ps --all --pod --format json",
		`[{"Id": "abc", "ImageID": "a1a1", "Labels": {"PODMAN_SYSTEMD_UNIT": "demo-app.service"}}, {"Id": "def", "Labels": null, "IsInfra": true}]`)}

	containers, err := client.Containers(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if containers[0].ImageID != "a1a1" || containers[0].Unit() != "demo-app.service" {
		t.Errorf("got %+v", containers[0])
	}

	if containers[1].Unit() != "" || !containers[1].IsInfra {
		t.Errorf("got %+v, want an infra container without a unit", containers[1])
	}
}

func TestImages(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman images --all --format json",
		`[{"Id": "c3c3", "Names": ["ghcr.io/example/demo:4"], "Size": 2000000000, "Created": 1795000000}, {"Id": "a1a1", "Names": null}]`)}

	images, err := client.Images(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if len(images) != 2 || *images[0].Size != 2000000000 || images[0].Created != 1795000000 || images[1].Names != nil || images[1].Size != nil {
		t.Errorf("got %+v", images)
	}
}

func TestAutoUpdateDryRun(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman auto-update --dry-run --format json",
		`[{"Unit": "demo-valkey.service", "ContainerID": "2222", "Updated": "pending"}, {"Unit": "demo-app.service", "ContainerID": "1111", "Updated": "false"}]`)}

	updates, err := client.AutoUpdateDryRun(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if len(updates) != 2 || updates[0].ContainerID != "2222" || updates[0].Updated != "pending" || string(updates[0].Raw["Unit"]) != `"demo-valkey.service"` {
		t.Errorf("got %+v", updates)
	}
}

func TestAutoUpdateDryRunWithoutContainers(t *testing.T) {
	for _, out := range []string{"", "null\n"} {
		client := Client{Binary: "podman", Run: answer("podman auto-update --dry-run --format json", out)}

		updates, err := client.AutoUpdateDryRun(context.Background())
		if err != nil || len(updates) != 0 {
			t.Errorf("%q: got %+v and %v, want none", out, updates, err)
		}
	}
}

func TestPortString(t *testing.T) {
	cases := map[string]Port{
		"0.0.0.0:8000->8080/tcp":           {HostPort: 8000, ContainerPort: 8080, Protocol: "tcp", Range: 1},
		"127.0.0.1:53->53/udp":             {HostIP: "127.0.0.1", HostPort: 53, ContainerPort: 53, Protocol: "udp"},
		"[::1]:9000->80/tcp":               {HostIP: "::1", HostPort: 9000, ContainerPort: 80},
		"0.0.0.0:8000-8009->8080-8089/tcp": {HostPort: 8000, ContainerPort: 8080, Range: 10},
	}

	for want, port := range cases {
		if got := port.String(); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestPods(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman pod ps --format json",
		`[{"Id": "5555", "Name": "scratch-pod", "Status": "Degraded", "Created": "2026-11-17T10:00:00.1Z", "Labels": {"PODMAN_SYSTEMD_UNIT": "scratch-pod.service"}, "Networks": ["podman"]}]`)}

	pods, err := client.Pods(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if len(pods) != 1 || pods[0].Unit() != "scratch-pod.service" || pods[0].Networks[0] != "podman" {
		t.Errorf("got %+v", pods)
	}
}

func TestStatsReadsALinePerContainer(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman stats --no-stream --format {{json .}}",
		"{\"Name\": \"demo-app\", \"CPU\": 2.5, \"MemUsage\": 300000000}\n{\"Name\": \"demo-valkey\", \"CPU\": 0.5, \"MemUsage\": 20000000}\n")}

	stats, err := client.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if len(stats) != 2 || stats[0].CPU != 2.5 || stats[1].MemUsage != 20000000 {
		t.Errorf("got %+v", stats)
	}
}

func TestByUnit(t *testing.T) {
	units := ByUnit([]Quadlet{{Name: "demo-app.container", UnitName: "demo-app.service"}})

	if units["demo-app.service"].Name != "demo-app.container" {
		t.Errorf("got %v", units)
	}
}

func TestInspect(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman container inspect -- 1111 2222",
		`[{"Id": "1111", "Name": "demo-app", "Mounts": [{"Type": "volume", "Name": "demo-data", "Source": "/volumes/demo-data/_data"}]}, {"Id": "2222", "Name": "demo-valkey"}]`)}

	inspected, err := client.Inspect(context.Background(), []string{"1111", "2222"})
	if err != nil {
		t.Fatal(err)
	}

	if len(inspected) != 2 || inspected[0].Mounts[0].Name != "demo-data" {
		t.Errorf("got %+v", inspected)
	}
}

func TestInspectRunsNothingForNone(t *testing.T) {
	client := Client{Binary: "podman", Run: func(context.Context, string, ...string) ([]byte, error) {
		t.Error("ran podman")

		return nil, nil
	}}

	if inspected, err := client.Inspect(context.Background(), nil); inspected != nil || err != nil {
		t.Errorf("got %v and %v", inspected, err)
	}
}

func TestVolumesAndNetworks(t *testing.T) {
	volumes, err := Client{Binary: "podman", Run: answer("podman volume inspect --all",
		`[{"Name": "media", "Driver": "local", "Options": {"type": "nfs", "device": "nas:/media"}}]`)}.Volumes(context.Background())
	if err != nil || volumes[0].Options["device"] != "nas:/media" {
		t.Errorf("got %+v and %v", volumes, err)
	}

	networks, err := Client{Binary: "podman", Run: answer("podman network ls --format json",
		`[{"name": "demo", "driver": "bridge", "subnets": [{"subnet": "10.89.0.0/24", "gateway": "10.89.0.1"}], "dns_enabled": true}]`)}.Networks(context.Background())
	if err != nil || networks[0].Subnets[0].Gateway != "10.89.0.1" || !networks[0].DNSEnabled {
		t.Errorf("got %+v and %v", networks, err)
	}
}

func TestStatsOf(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman stats --no-stream --format {{json .}} -- demo-app",
		`{"Name": "demo-app", "CPU": 6.21, "MemUsage": 100, "MemLimit": 200, "Network": {"eth0": {"RxBytes": 10, "TxBytes": 1}}, "BlockInput": 3, "BlockOutput": 4, "PIDs": 42}`)}

	stat, err := client.StatsOf(context.Background(), "demo-app")
	if err != nil {
		t.Fatal(err)
	}

	if stat.CPU != 6.21 || stat.MemLimit != 200 || stat.Network["eth0"].RxBytes != 10 || stat.BlockOutput != 4 || stat.PIDs != 42 {
		t.Errorf("got %+v", stat)
	}

	if _, err := (Client{Binary: "podman", Run: answer("podman stats --no-stream --format {{json .}} -- demo-app", "")}).StatsOf(context.Background(), "demo-app"); err == nil {
		t.Error("got no error for no stats")
	}
}

func TestLogsRunsCombined(t *testing.T) {
	want := "podman logs --timestamps --tail 5 -- abc"
	client := Client{Binary: "podman", Run: answer("never", ""), Combined: answer(want, "out\nerr\n")}

	if out, err := client.Logs(context.Background(), "abc", 5); err != nil || string(out) != "out\nerr\n" {
		t.Errorf("got %q, %v", out, err)
	}

	// Without Combined, as in tests, it's Run...
	client = Client{Binary: "podman", Run: answer(want, "out\n")}

	if out, err := client.Logs(context.Background(), "abc", 5); err != nil || string(out) != "out\n" {
		t.Errorf("got %q, %v", out, err)
	}
}

func TestSecrets(t *testing.T) {
	client := Client{Binary: "podman", Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		switch call := strings.Join(append([]string{name}, args...), " "); call {
		case "podman secret ls --quiet":
			return []byte("aaa\nbbb\n"), nil
		case "podman secret inspect -- aaa bbb":
			return []byte(`[{"ID": "aaa", "Spec": {"Name": "db-password", "Driver": {"Name": "file"}}, "UpdatedAt": "2026-10-25T09:00:00.5Z"}, {"ID": "bbb", "Spec": {"Name": "token"}}]`), nil
		default:
			return nil, errors.New("unexpected call: " + call)
		}
	}}

	secrets, err := client.Secrets(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if len(secrets) != 2 || secrets[0].Spec.Name != "db-password" || secrets[0].Spec.Driver.Name != "file" || secrets[0].UpdatedAt != "2026-10-25T09:00:00.5Z" {
		t.Errorf("got %+v", secrets)
	}
}

func TestSecretsWithoutAny(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman secret ls --quiet", "\n")}

	if secrets, err := client.Secrets(context.Background()); err != nil || secrets != nil {
		t.Errorf("got %+v, %v, want none and no inspect", secrets, err)
	}
}

func TestPull(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman pull --quiet -- docker.io/library/valkey:9", "sha256:abc\n")}

	if err := client.Pull(context.Background(), "docker.io/library/valkey:9"); err != nil {
		t.Error(err)
	}
}

func TestRemoveImage(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman image rm -- e5e5e5e5e5e5", "Untagged: x\nDeleted: e5e5\n")}

	if err := client.RemoveImage(context.Background(), "e5e5e5e5e5e5"); err != nil {
		t.Error(err)
	}
}

func TestPrune(t *testing.T) {
	for kind, want := range map[string]string{
		"image":     "podman image prune --all --force",
		"container": "podman container prune --force",
		"volume":    "podman volume prune --force",
		"network":   "podman network prune --force",
	} {
		client := Client{Binary: "podman", Run: answer(want, "one\ntwo\n")}

		removed, err := client.Prune(context.Background(), kind)
		if err != nil || strings.Join(removed, " ") != "one two" {
			t.Errorf("%s: got %q and %v", kind, removed, err)
		}
	}

	if removed, err := (Client{Binary: "podman", Run: answer("podman network prune --force", "")}).Prune(context.Background(), "network"); err != nil || len(removed) != 0 {
		t.Errorf("got %q and %v, want nothing", removed, err)
	}
}

func TestIsExecError(t *testing.T) {
	cases := []struct {
		code   int
		stderr string
		want   bool
	}{
		{125, "", true},
		{255, "Error: unable to find user ghost: no matching entries in passwd file\n", true},
		{255, "warning: x\nError: workdir \"/nope\" does not exist\n", true},
		{255, "ssh: connect to host db port 22: Connection refused\n", false},
		{255, "Error: in the middle\nthen the command went on\n", false},
		{1, "Error: the command's own\n", false},
		{0, "", false},
	}

	for _, c := range cases {
		if got := IsExecError(c.code, c.stderr); got != c.want {
			t.Errorf("IsExecError(%d, %q) = %v, want %v", c.code, c.stderr, got, c.want)
		}
	}
}

func TestAct(t *testing.T) {
	client := Client{Binary: "podman", Run: answer("podman restart -- scratch", "scratch\n")}

	if err := client.Act(context.Background(), "restart", "scratch"); err != nil {
		t.Error(err)
	}
}

func TestExec(t *testing.T) {
	var call string
	var gotStdin io.Reader

	client := Client{Binary: "podman", Stream: func(_ context.Context, stdin io.Reader, stdout, _ io.Writer, name string, args ...string) (int, error) {
		call, gotStdin = strings.Join(append([]string{name}, args...), " "), stdin
		_, _ = io.WriteString(stdout, "out")

		return 3, nil
	}}

	var stdout bytes.Buffer
	stdin := strings.NewReader("p4ss")

	code, err := client.Exec(context.Background(), Exec{Container: "demo-app", Command: []string{"sh", "-c", "exit 3"}, User: "-x", Workdir: "/app", Interactive: true}, stdin, &stdout, io.Discard)
	if err != nil || code != 3 || stdout.String() != "out" || gotStdin != stdin {
		t.Errorf("got %d, %v and %q", code, err, stdout.String())
	}

	if call != "podman exec --interactive --user=-x --workdir=/app -- demo-app sh -c exit 3" {
		t.Errorf("ran %q", call)
	}

	if _, _ = client.Exec(context.Background(), Exec{Container: "demo-app", Command: []string{"true"}}, stdin, io.Discard, io.Discard); call != "podman exec -- demo-app true" || gotStdin != nil {
		t.Errorf("ran %q with stdin %v, want no stdin", call, gotStdin)
	}
}

func TestRemove(t *testing.T) {
	for _, kind := range []string{"secret", "volume", "network"} {
		client := Client{Binary: "podman", Run: answer("podman "+kind+" rm -- demo", "demo\n")}

		if err := client.Remove(context.Background(), kind, "demo"); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
}

func TestCreateSecretPassesTheValueOnStdin(t *testing.T) {
	var call, value string

	client := Client{Binary: "podman", Stream: func(_ context.Context, stdin io.Reader, _, stderr io.Writer, name string, args ...string) (int, error) {
		call = strings.Join(append([]string{name}, args...), " ")
		read, _ := io.ReadAll(stdin)
		value = string(read)

		if strings.Contains(call, "taken") {
			_, _ = io.WriteString(stderr, "Error: taken: secret name in use\n")

			return 125, nil
		}

		return 0, nil
	}}

	if err := client.CreateSecret(context.Background(), "db-password", "pass", true, strings.NewReader("s3cret")); err != nil {
		t.Fatal(err)
	}

	if call != "podman secret create --driver=pass --replace -- db-password -" || value != "s3cret" {
		t.Errorf("ran %q with %q", call, value)
	}

	if err := client.CreateSecret(context.Background(), "taken", "file", false, strings.NewReader("x")); err == nil || err.Error() != "podman secret: Error: taken: secret name in use" {
		t.Errorf("got %v", err)
	}
}

func TestExportVolumeSaysWhenTheReaderStopped(t *testing.T) {
	client := Client{Binary: "podman", Stream: func(context.Context, io.Reader, io.Writer, io.Writer, string, ...string) (int, error) {
		return 0, errors.New("podman: signal: broken pipe")
	}}

	if err := client.ExportVolume(context.Background(), "demo-data", io.Discard); err == nil || err.Error() != "the archive's reader stopped reading before its end" {
		t.Errorf("got %v", err)
	}
}
